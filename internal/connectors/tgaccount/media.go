package tgaccount

// A picture or a file sent with send and note: the file is read on the machine that holds the session, uploaded, and
// sent as a photo (a picture Telegram takes as one) or as a document, the text as its caption.

import (
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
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
}

// mediaOf checks the file argument: an absolute path of a regular file on this machine, not in a hidden folder (where
// keys and sessions are kept) unless in one of harnessly's own folders of media, and not too large. as "file" sends a
// picture as a file.
func mediaOf(raw, as string) (*media, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(as)) {
	case "", "auto", "photo", "file", "document":
	default:
		return nil, connectors.Sayf("as: photo (a picture is sent as a photo by default) or file")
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
	}
	if as == "photo" && !m.photo {
		return nil, connectors.Sayf("as: only a JPEG, PNG or WebP picture up to %s goes as a photo; send %s as a file", sizeOf(photoMax), m.name)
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
	t, _, _ := strings.Cut(sniffed, ";")
	return t
}

func photoMime(t string) bool { return t == "image/jpeg" || t == "image/png" || t == "image/webp" }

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
	if !m.photo {
		if photoMime(m.mime) {
			// A picture asked as a file stays a file, not a photo Telegram compresses.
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
