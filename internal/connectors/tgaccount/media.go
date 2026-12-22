package tgaccount

// A picture, video or file sent with send and note: the file is read on the machine that holds the session, uploaded,
// and sent as a photo (a picture Telegram takes as one), as a streamable video, or as a document, the text as its
// caption.

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

const (
	// captionMax is the longest caption of a photo or a file Telegram takes from an account without Premium.
	captionMax = 1024
	// photoMax is the largest picture Telegram takes as a photo; a larger one goes as a file.
	photoMax = 10 << 20
	// fileMax is the largest file one send uploads.
	fileMax = 200 << 20
	// mediaTimeout bounds a send with a file: the upload takes longer than a message.
	mediaTimeout = 10 * time.Minute
)

// mediaDirs are harnessly's own folders of pictures and files (drawn pictures, made media, the chats' uploads): they
// are inside a hidden folder, and a file may still be sent from them.
var mediaDirs atomic.Pointer[[]string]

// SetMediaDirs names the hidden folders a file may still be sent from. The runtime sets it.
func SetMediaDirs(dirs ...string) {
	var real []string
	for _, d := range dirs {
		if d == "" {
			continue
		}
		if r, err := filepath.EvalSymlinks(d); err == nil {
			d = r
		}
		real = append(real, filepath.Clean(d))
	}
	mediaDirs.Store(&real)
}

// media is a file to send.
type media struct {
	path  string
	name  string
	mime  string
	size  int64
	photo bool
	video bool
}

// mediaOf checks the file argument: an absolute path of a regular file on this machine, not in a hidden folder (where
// keys and sessions are kept) unless in one of harnessly's own folders of media, and not too large. as "file" sends a
// picture or video as a document.
func mediaOf(raw, as string) (*media, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(as)) {
	case "", "auto", "photo", "video", "file", "document":
	default:
		return nil, connectors.Sayf("as: photo (the default for a picture), video (the default for MP4/MOV/WebM), or file")
	}
	if !filepath.IsAbs(raw) {
		return nil, connectors.Sayf("file: the absolute path of the file on this machine, usually in the chat's folder")
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil {
		return nil, connectors.Sayf("file: no file %s on this machine", raw)
	}
	st, err := os.Stat(real)
	if err != nil || !st.Mode().IsRegular() {
		return nil, connectors.Sayf("file: %s is not a file", raw)
	}
	if hidden(real) {
		return nil, connectors.Sayf("file: a file of a hidden folder is not sent (%s): copy it into the chat's folder first", real)
	}
	if st.Size() == 0 {
		return nil, connectors.Sayf("file: %s is empty", raw)
	}
	if st.Size() > fileMax {
		return nil, connectors.Sayf("file: at most %s in one send, %s is %s", sizeOf(fileMax), raw, sizeOf(st.Size()))
	}
	m := &media{path: real, name: filepath.Base(real), size: st.Size(), mime: mimeOf(real)}
	as = strings.ToLower(strings.TrimSpace(as))
	if as != "file" && as != "document" {
		m.photo = photoMime(m.mime) && m.size <= photoMax
		m.video = !m.photo && videoMime(m.mime)
	}
	if as == "photo" && !m.photo {
		return nil, connectors.Sayf("as: only a JPEG, PNG or WebP picture up to %s goes as a photo; send %s as a file", sizeOf(photoMax), m.name)
	}
	if as == "video" && !m.video {
		return nil, connectors.Sayf("as: only a video (MP4, MOV, WebM) goes as a video; send %s as a file", m.name)
	}
	return m, nil
}

// hidden says the path has a hidden folder or name in it, and is in none of harnessly's own folders of media.
func hidden(path string) bool {
	if p := mediaDirs.Load(); p != nil {
		for _, d := range *p {
			if rel, err := filepath.Rel(d, path); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
				return hiddenParts(rel)
			}
		}
	}
	return hiddenParts(path)
}

func hiddenParts(path string) bool {
	for _, part := range strings.Split(path, string(filepath.Separator)) {
		if strings.HasPrefix(part, ".") && part != "." && part != ".." {
			return true
		}
	}
	return false
}

// mimeOf is the file's type by its first bytes, or by its extension when they say nothing.
func mimeOf(path string) string {
	var head [512]byte
	n := 0
	if f, err := os.Open(path); err == nil {
		n, _ = io.ReadFull(f, head[:])
		_ = f.Close()
	}
	sniffed := http.DetectContentType(head[:n])
	if t, _, _ := strings.Cut(sniffed, ";"); t != "application/octet-stream" && t != "text/plain" {
		return t
	}
	if t := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); t != "" {
		t, _, _ = strings.Cut(t, ";")
		return t
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mov":
		return "video/quicktime"
	case ".webm":
		return "video/webm"
	case ".mkv":
		return "video/x-matroska"
	}
	t, _, _ := strings.Cut(sniffed, ";")
	return t
}

func photoMime(t string) bool { return t == "image/jpeg" || t == "image/png" || t == "image/webp" }

func videoMime(t string) bool {
	return t == "video/mp4" || t == "video/quicktime" || t == "video/webm" || t == "video/x-m4v" || t == "video/x-matroska"
}

// probeVideo reads duration and display dimensions via ffprobe when installed. Best-effort: returns zeros on failure.
func probeVideo(ctx context.Context, path string) (duration float64, w, h int) {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(pctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height,duration:stream_side_data=rotation:format=duration",
		"-of", "json", path).Output()
	if err != nil {
		return 0, 0, 0
	}
	var parsed struct {
		Streams []struct {
			Width    int    `json:"width"`
			Height   int    `json:"height"`
			Duration string `json:"duration"`
			SideData []struct {
				Rotation int `json:"rotation"`
			} `json:"side_data_list"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return 0, 0, 0
	}
	if len(parsed.Streams) > 0 {
		s := parsed.Streams[0]
		w, h = s.Width, s.Height
		for _, sd := range s.SideData {
			if sd.Rotation == 90 || sd.Rotation == -90 || sd.Rotation == 270 || sd.Rotation == -270 {
				w, h = h, w
				break
			}
		}
		if d, err := strconv.ParseFloat(s.Duration, 64); err == nil && d > 0 && !math.IsNaN(d) {
			duration = d
		}
	}
	if duration == 0 {
		if d, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && d > 0 && !math.IsNaN(d) {
			duration = d
		}
	}
	return duration, w, h
}

// makeVideoThumb extracts a small JPEG preview frame via ffmpeg when installed. Best-effort: returns nil on failure.
func makeVideoThumb(ctx context.Context, path string) []byte {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(tctx, "ffmpeg", "-v", "error", "-ss", "0.5", "-i", path,
		"-frames:v", "1", "-vf", "scale='min(320,iw)':-2", "-f", "image2pipe", "-vcodec", "mjpeg", "-q:v", "5", "-").Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	return out
}

// photoRefused says Telegram did not take the picture as a photo (its sides, its format), so it goes as a file.
func photoRefused(err error) bool {
	return tgerr.Is(err, "PHOTO_INVALID_DIMENSIONS", "PHOTO_EXT_INVALID", "PHOTO_INVALID", "PHOTO_SAVE_FILE_INVALID",
		"IMAGE_PROCESS_FAILED", "PHOTO_CROP_SIZE_SMALL", "PHOTO_FILE_MISSING")
}

// sendMedia uploads the file and sends it to peer with the caption. A picture Telegram does not take as a photo is
// sent as a file, from the same upload.
func sendMedia(ctx context.Context, api *tg.Client, peer tg.InputPeerClass, m *media, caption string,
	entities []tg.MessageEntityClass, reply, at int) (tg.UpdatesClass, error) {
	f, err := os.Open(m.path)
	if err != nil {
		return nil, connectors.Sayf("file: cannot read %s", m.path)
	}
	defer f.Close()
	file, err := uploader.NewUploader(api).Upload(ctx, uploader.NewUpload(m.name, f, m.size))
	if err != nil {
		return nil, err
	}
	send := func(in tg.InputMediaClass) (tg.UpdatesClass, error) {
		req := &tg.MessagesSendMediaRequest{Peer: peer, Media: in, Message: caption, RandomID: randomID()}
		if len(entities) > 0 {
			req.SetEntities(entities)
		}
		if reply > 0 {
			req.SetReplyTo(&tg.InputReplyToMessage{ReplyToMsgID: reply})
		}
		if at > 0 {
			req.SetScheduleDate(at)
		}
		return api.MessagesSendMedia(ctx, req)
	}
	doc := &tg.InputMediaUploadedDocument{File: file, MimeType: m.mime,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: m.name}}}
	if m.video {
		dur, w, h := probeVideo(ctx, m.path)
		attr := &tg.DocumentAttributeVideo{Duration: dur, W: w, H: h, SupportsStreaming: true}
		doc.Attributes = append([]tg.DocumentAttributeClass{attr}, doc.Attributes...)
		if thumb := makeVideoThumb(ctx, m.path); len(thumb) > 0 {
			if tf, err := uploader.NewUploader(api).FromBytes(ctx, "thumb.jpg", thumb); err == nil {
				doc.SetThumb(tf)
			}
		}
		return send(doc)
	}
	if !m.photo {
		if photoMime(m.mime) || videoMime(m.mime) {
			// A picture or video asked as a file stays a file, not compressed or streamed media.
			doc.ForceFile = true
		}
		return send(doc)
	}
	res, err := send(&tg.InputMediaUploadedPhoto{File: file})
	if photoRefused(err) {
		doc.ForceFile = true
		return send(doc)
	}
	return res, err
}
