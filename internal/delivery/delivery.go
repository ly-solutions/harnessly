// Package delivery is a file the agent hands to the person on purpose (`harnessly deliver <path>`, the MCP tool
// deliver_file): what the platform records of it, how the record travels in the tool's result, and how it reads.
//
// The record is a line of the tool's result, so the transcript keeps it: the feed finds it there (a card in the chat)
// and the pane's watcher finds it there (the file opens once), after a reload and after a restart alike. Files the agent
// only edits never make one: only the call that names the file does.
package delivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/files"
)

// Host is the address a record is written under: it never resolves, it only says what the line is.
const Host = "delivered.harnessly.invalid"

// Info is a delivered file.
type Info struct {
	// Path is the real, absolute path.
	Path   string
	Name   string
	Title  string
	Mime   string
	Size   int64
	SHA256 string
}

// Link writes the record as one address.
func Link(i Info) string {
	q := url.Values{}
	q.Set("path", i.Path)
	q.Set("name", i.Name)
	if i.Title != "" {
		q.Set("title", i.Title)
	}
	q.Set("mime", i.Mime)
	q.Set("size", strconv.FormatInt(i.Size, 10))
	q.Set("sha256", i.SHA256)
	return "https://" + Host + "/file?" + q.Encode()
}

// ParseLink reads a record back; ok is false for any other address or a record that lacks its path.
func ParseLink(link string) (Info, bool) {
	u, err := url.Parse(link)
	if err != nil || u.Host != Host || u.Path != "/file" {
		return Info{}, false
	}
	q := u.Query()
	size, err := strconv.ParseInt(q.Get("size"), 10, 64)
	i := Info{Path: q.Get("path"), Name: q.Get("name"), Title: q.Get("title"), Mime: q.Get("mime"), Size: size, SHA256: q.Get("sha256")}
	if err != nil || size < 0 || !path.IsAbs(i.Path) || i.Name == "" {
		return Info{}, false
	}
	return i, true
}

// LinksIn are the records among links, each file once, as it was handed over last: one command may hand over several.
func LinksIn(links []string) []Info {
	var out []Info
	at := map[string]int{}
	for _, l := range links {
		i, ok := ParseLink(l)
		if !ok {
			continue
		}
		if n, had := at[i.Path]; had {
			out[n] = i
			continue
		}
		at[i.Path] = len(out)
		out = append(out, i)
	}
	return out
}

var mimes = map[string]string{
	"zip": "application/zip", "gz": "application/gzip", "tgz": "application/gzip", "tar": "application/x-tar",
	"7z": "application/x-7z-compressed", "pdf": "application/pdf",
	"docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	"xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"doc":  "application/msword", "xls": "application/vnd.ms-excel", "ppt": "application/vnd.ms-powerpoint",
	"csv": "text/csv", "json": "application/json", "txt": "text/plain", "md": "text/markdown", "markdown": "text/markdown",
	"html": "text/html", "htm": "text/html", "png": "image/png", "jpg": "image/jpeg", "jpeg": "image/jpeg",
	"gif": "image/gif", "webp": "image/webp", "svg": "image/svg+xml", "mp4": "video/mp4", "webm": "video/webm",
	"mov": "video/quicktime", "mp3": "audio/mpeg", "wav": "audio/wav", "m4a": "audio/mp4", "ogg": "audio/ogg",
	"flac": "audio/flac", "avif": "image/avif", "heic": "image/heic", "ico": "image/x-icon", "tsv": "text/tab-separated-values",
	"xml": "application/xml", "yaml": "application/yaml", "yml": "application/yaml", "log": "text/plain", "sql": "text/plain",
	"css": "text/css", "js": "text/javascript", "ics": "text/calendar", "rtf": "application/rtf", "epub": "application/epub+zip",
	"odt": "application/vnd.oasis.opendocument.text", "ods": "application/vnd.oasis.opendocument.spreadsheet",
	"odp": "application/vnd.oasis.opendocument.presentation", "bz2": "application/x-bzip2", "xz": "application/x-xz",
}

// MimeOf is the type of a file by its extension; application/octet-stream for any other.
func MimeOf(name string) string {
	if m, ok := mimes[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]; ok {
		return m
	}
	return "application/octet-stream"
}

// Refusal is why a file is not delivered, in the words the agent reads.
type Refusal struct {
	Status int
	Text   string
}

func (r *Refusal) Error() string { return r.Text }

// Describe resolves a file under the access rules (the workspace's folders, no secrets, no links out of them), and reads
// its size and sha256. title is what the card is called ("" for the file's name).
//
// A folder is handed over as one zip of it (named after the folder), written into PackDir by the same rules as a
// download of the folder: its secrets are left out.
func Describe(a *files.Access, requested, title string) (Info, *Refusal) {
	if item, refused := a.ResolveDownload(requested, a.Allowed); refused == nil && item.Dir {
		packed, err := pack(a, item)
		if err != nil {
			return Info{}, &Refusal{Status: 500, Text: "the folder could not be packed into a zip: " + err.Error()}
		}
		requested = packed
	}
	t := a.Download(requested)
	if !t.OK {
		return Info{}, &Refusal{Status: t.Status, Text: t.Text}
	}
	sum, err := sumOf(t.Real)
	if err != nil {
		return Info{}, &Refusal{Status: 404, Text: err.Error()}
	}
	name := path.Base(t.Real)
	return Info{Path: t.Real, Name: name, Title: strings.TrimSpace(title), Mime: MimeOf(name), Size: t.Size, SHA256: sum}, nil
}

// PackDir is where a folder handed over is packed; it lies under the machine's temporary folder, which the workspace's
// access lets out.
var PackDir = filepath.Join(os.TempDir(), "harnessly-delivered")

// pack writes the folder as <PackDir>/<random>/<folder>.zip and answers its path.
func pack(a *files.Access, item files.DownloadItem) (string, error) {
	if err := os.MkdirAll(PackDir, 0o700); err != nil {
		return "", err
	}
	sweepPacked(time.Now())
	dir, err := os.MkdirTemp(PackDir, "zip-")
	if err != nil {
		return "", err
	}
	out := filepath.Join(dir, files.ZipName([]files.DownloadItem{item}, ""))
	f, err := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", err
	}
	werr := a.WriteZip(context.Background(), f, item, a.Allowed)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.RemoveAll(dir)
		return "", errors.Join(werr, cerr)
	}
	return out, nil
}

// packedFor is how long a packed copy waits for its download.
const packedFor = 7 * 24 * time.Hour

// sweepPacked removes the copies nobody comes for any more.
func sweepPacked(now time.Time) {
	list, _ := os.ReadDir(PackDir)
	for _, e := range list {
		if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > packedFor {
			_ = os.RemoveAll(filepath.Join(PackDir, e.Name()))
		}
	}
}

// sumOf is the sha256 of the file's bytes, opened without following a link at its end.
func sumOf(real string) (string, error) {
	f, err := os.OpenFile(real, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return "", fmt.Errorf("the file cannot be read")
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("the file cannot be read")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Message is what the tool answers the agent: one line for the person's card (the record) and what to do next.
func Message(i Info) string {
	return "Delivered " + i.Name + ": the person sees it in the chat and can open or download it.\n" + Link(i)
}

// opensByItself: the pane shows these without being asked twice (a document, a page, a picture, an archive's contents); an
// office file, a media file or a binary is only downloaded, so the pane stays as the person left it.
var opensByItself = map[string]bool{
	"md": true, "markdown": true, "html": true, "htm": true, "pdf": true, "txt": true, "csv": true, "json": true,
	"png": true, "jpg": true, "jpeg": true, "gif": true, "webp": true, "svg": true, "zip": true,
}

// Opens says whether the pane opens the file at the moment it is handed over.
func (i Info) Opens() bool {
	return opensByItself[strings.ToLower(strings.TrimPrefix(path.Ext(i.Name), "."))]
}
