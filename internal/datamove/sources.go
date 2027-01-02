package datamove

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/delivery"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Kinds of the move: the store collections the objects go to (filestore.KindUploads, KindFiles, KindHandoff).
const (
	KindUploads = "uploads"
	KindFiles   = "files"
	KindHandoff = "handoff"
)

// Uploads are the files people put into chats: <dir>/<id> with its AttachmentRef in <dir>/<id>.json (wire.Uploads).
type Uploads struct{ Dir string }

func (Uploads) Kind() string { return KindUploads }

func (u Uploads) List(ctx context.Context) ([]Item, error) {
	refs, err := filepath.Glob(filepath.Join(u.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, f := range refs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var ref struct{ ID, Name, Mime string }
		if json.Unmarshal(raw, &ref) != nil || ref.ID == "" || ref.ID+".json" != filepath.Base(f) {
			continue
		}
		out = append(out, Item{Kind: KindUploads, Object: ref.ID, Path: u.blob(ref.ID), Mime: ref.Mime, Name: ref.Name})
	}
	return out, nil
}

// blob is the file that holds an upload's bytes: <id><ext> since uploads carry their type's extension (wire.uploadExt),
// <id> for one from before. The bare name stands when neither is on the disk, so the move reports it gone.
func (u Uploads) blob(id string) string {
	bare := filepath.Join(u.Dir, id)
	named, _ := filepath.Glob(bare + ".*")
	for _, p := range named {
		if !strings.HasSuffix(p, ".json") {
			if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
				return p
			}
		}
	}
	return bare
}

// Handoffs are the handoff and merge notes (internal/handoff): <dir>/drafts/… and <dir>/claimed/…, *.jsonl.
type Handoffs struct{ Dir string }

func (Handoffs) Kind() string { return KindHandoff }

func (h Handoffs) List(ctx context.Context) ([]Item, error) {
	var out []Item
	err := filepath.WalkDir(h.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return nil
		}
		rel, err := filepath.Rel(h.Dir, p)
		if err != nil {
			return nil
		}
		out = append(out, Item{Kind: KindHandoff, Object: filepath.ToSlash(rel), Path: p})
		return nil
	})
	return out, err
}

// Delivered are the files the agents handed over (`harnessly deliver`): each left a record (delivery.Link) in its
// chat's transcript with the path and the sha256 of the bytes it showed. Transcripts are read once each, by size and
// time, at a pace that leaves the disk to the agents.
type Delivered struct {
	// Transcripts lists the transcripts of the runtime's chats.
	Transcripts func(ctx context.Context) []string
	// Pause is the rest after each transcript read (20 ms).
	Pause time.Duration

	seen map[string]scanned
}

type scanned struct {
	file  os.FileInfo
	items []Item
}

func (*Delivered) Kind() string { return KindFiles }

var (
	toolResult = []byte(`"tool_result"`)
	callOutput = []byte(`"function_call_output"`)
)

// scanRate is how many bytes of transcripts a second the inventory reads at most.
const scanRate = 32 << 20

// A JSON line can encode ampersands as \u0026. Recognize them in the
// record and decode the URL alone, without keeping the rest of the line.
const recordPrefix = "https://" + delivery.Host + "/file?"

var deliveredRe = regexp.MustCompile(regexp.QuoteMeta(recordPrefix) + `(?:[^\s"'\\<>)\]]|\\u0026)+`)

func (d *Delivered) List(ctx context.Context) ([]Item, error) {
	if d.Transcripts == nil {
		return nil, nil
	}
	// One buffer per pass, allocated only on a miss. Keep entries only
	// for files still present after a completed inventory.
	var reader *bufio.Reader
	next := make(map[string]scanned)
	pause := d.Pause
	if pause <= 0 {
		pause = 20 * time.Millisecond
	}
	bySha := map[string]Item{}
	for _, t := range d.Transcripts(ctx) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fi, err := os.Stat(t)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		// If multiple chats share a path, reuse this pass's scan but
		// keep their original order when resolving duplicate file names.
		s, ok := next[t]
		if !ok {
			s, ok = d.seen[t]
		}
		if !ok || !os.SameFile(s.file, fi) || s.file.Size() != fi.Size() || !s.file.ModTime().Equal(fi.ModTime()) {
			if reader == nil {
				reader = bufio.NewReaderSize(nil, 1<<20)
			}
			items, err := scanTranscript(ctx, reader, t)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				continue
			}
			s = scanned{file: fi, items: items}
			// At most scanRate bytes a second over the transcripts, so a machine with gigabytes of them keeps its
			// disk for its agents while the move reads.
			rest := pause
			if byRate := time.Duration(float64(fi.Size()) / scanRate * float64(time.Second)); byRate > rest {
				rest = byRate
			}
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(rest):
			}
		}
		next[t] = s
		for _, it := range s.items {
			bySha[it.Object] = it
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.seen = next
	out := make([]Item, 0, len(bySha))
	for _, it := range bySha {
		out = append(out, it)
	}
	return out, nil
}

// scanTranscript considers only tool replies. A link the person or
// the agent typed on a separate line must not count as a delivery.
func scanTranscript(ctx context.Context, r *bufio.Reader, path string) ([]Item, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r.Reset(f)
	var out []Item
	var start, offset int64
	var hint recordHint
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, readErr := r.ReadSlice('\n')
		offset += int64(len(line))
		if errors.Is(readErr, bufio.ErrBufferFull) {
			hint.add(line)
			continue
		}
		if readErr != nil && readErr != io.EOF {
			return nil, readErr
		}
		if offset-start == int64(len(line)) {
			// Ordinary lines never leave the reader's buffer.
			if bytes.Contains(line, []byte(recordPrefix)) && hasToolReply(line) {
				for _, link := range deliveredRe.FindAll(line, -1) {
					out = addDelivery(out, link)
				}
			}
		} else {
			hint.add(line)
			if hint.tool && hint.link {
				// Exceptional long tool output: read only its matching
				// URLs into memory, never the entire output or image.
				out, err = longDeliveries(ctx, out, f, start, offset)
				if err != nil {
					return nil, err
				}
			}
			hint = recordHint{}
		}
		if readErr == io.EOF {
			return out, nil
		}
		start = offset
	}
}

func hasToolReply(b []byte) bool {
	return bytes.Contains(b, toolResult) || bytes.Contains(b, callOutput)
}

// A record or tool marker can cross any reader boundary. Keep only the
// overlap needed to recognize it. The URL prefix is the longest marker.
type recordHint struct {
	tool, link bool
	tail       [len(recordPrefix)]byte
	n          int
}

func (h *recordHint) check(b []byte) {
	h.tool = h.tool || hasToolReply(b)
	h.link = h.link || bytes.Contains(b, []byte(recordPrefix))
}

func (h *recordHint) add(b []byte) {
	h.check(b)
	if h.tool && h.link {
		return
	}
	if h.n > 0 {
		var edge [2 * len(recordPrefix)]byte
		copy(edge[:], h.tail[:h.n])
		n := h.n + copy(edge[h.n:], b[:min(len(b), len(h.tail))])
		h.check(edge[:n])
		if len(b) < len(h.tail) {
			h.n = copy(h.tail[:], edge[max(0, n-len(h.tail)):n])
			return
		}
	}
	h.n = copy(h.tail[:], b[max(0, len(b)-len(h.tail)):])
}

func longDeliveries(ctx context.Context, out []Item, f *os.File, start, end int64) ([]Item, error) {
	var r bufio.Reader
	for start < end {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r.Reset(io.NewSectionReader(f, start, end-start))
		loc := deliveredRe.FindReaderIndex(&r)
		if loc == nil {
			break
		}
		link := make([]byte, loc[1]-loc[0])
		if _, err := f.ReadAt(link, start+int64(loc[0])); err != nil {
			return nil, err
		}
		out = addDelivery(out, link)
		start += int64(loc[1])
	}
	return out, nil
}

func addDelivery(out []Item, raw []byte) []Item {
	i, ok := delivery.ParseLink(strings.ReplaceAll(string(raw), `\u0026`, "&"))
	if !ok || len(i.SHA256) != 64 {
		return out
	}
	return append(out, Item{Kind: KindFiles, Object: i.SHA256, Path: i.Path, Sha256: i.SHA256, RecordedSize: i.Size, Mime: i.Mime, Name: i.Name})
}

// KindSidebar is the machine's sidebar (hubproto.MigrationSidebarKind): its projects and favorites, merged into its
// person's sidebar on the hub, once and then whenever a project is new.
const KindSidebar = hubproto.MigrationSidebarKind

// Sidebar is the machine's projects and favorites. Read returns them (nil: nothing to merge); Send merges them into the
// person's sidebar and says whether the hub lists the machine as merged (ErrNotKept: the hub keeps no sidebar).
type Sidebar struct {
	Read func(ctx context.Context) (*hubproto.MigrationSidebar, error)
	Send func(ctx context.Context, side hubproto.MigrationSidebar) (bool, error)
}

func (Sidebar) Kind() string { return KindSidebar }

func (s Sidebar) List(ctx context.Context) ([]Item, error) {
	side, err := s.Read(ctx)
	if err != nil || side == nil {
		return nil, err
	}
	if len(side.Projects) == 0 && (side.Favorites == nil || len(side.Favorites.Groups) == 0 && len(side.Favorites.Loose) == 0) {
		return nil, nil
	}
	data, err := json.Marshal(side)
	if err != nil {
		return nil, err
	}
	send := *side
	return []Item{{Kind: KindSidebar, Object: hubproto.MigrationSidebarObject, Name: "sidebar", Data: data,
		Deliver: func(ctx context.Context, _ []byte) error {
			merged, err := s.Send(ctx, send)
			if err == nil && !merged {
				err = errors.New("the hub took the sidebar and does not list the machine as merged")
			}
			return err
		}}}, nil
}
