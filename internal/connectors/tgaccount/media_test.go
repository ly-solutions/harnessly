package tgaccount

// send and note with a file: a picture goes as a photo with its caption, anything else (or a picture asked as a file)
// as a document; a picture Telegram refuses as a photo goes as a file; files of hidden folders, relative paths and
// long captions are refused before anything is uploaded.

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// mediaFake is a Telegram that takes uploads and sends of media, and refuses the first photo when asked to.
type mediaFake struct {
	parts       int
	sent        []*tg.MessagesSendMediaRequest
	refusePhoto bool
}

func (m *mediaFake) tg() *fakeTG {
	return &fakeTG{handle: func(req bin.Encoder) (bin.Encoder, error) {
		switch r := req.(type) {
		case *tg.UploadSaveFilePartRequest:
			m.parts++
			return &tg.BoolTrue{}, nil
		case *tg.UploadSaveBigFilePartRequest:
			m.parts++
			return &tg.BoolTrue{}, nil
		case *tg.MessagesSendMediaRequest:
			m.sent = append(m.sent, r)
			if _, ok := r.Media.(*tg.InputMediaUploadedPhoto); ok && m.refusePhoto {
				return nil, tgerr.New(400, "PHOTO_INVALID_DIMENSIONS")
			}
			return &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: 400 + len(m.sent), RandomID: r.RandomID}}}, nil
		}
		return nil, fmt.Errorf("unexpected %T", req)
	}}
}

func writePNG(t *testing.T, path string) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(1, 1, color.RGBA{R: 255, A: 255})
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSendPhotoAndFile(t *testing.T) {
	in := instance(t, nil, nil)
	bookOf(in).learn(nil, []tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 99, Title: "Team", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}})
	m := &mediaFake{}
	live(t, in, m.tg())
	dir := t.TempDir()
	pic := filepath.Join(dir, "cat.png")
	writePNG(t, pic)
	doc := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(doc, []byte("quarterly numbers\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	act := func(action string, args map[string]string) (string, error) {
		res, err := (accountConn{}).Act(context.Background(), in, action, args)
		return res.Text, err
	}

	// A picture with a caption goes as a photo, the caption styled.
	text, err := act("send", map[string]string{"chat": "-1000000000009", "file": pic, "text": "**look**", "reply": "5"})
	if err != nil {
		t.Fatal(err)
	}
	if text != "Sent the photo cat.png to Team, message 401" || m.parts == 0 {
		t.Fatalf("result: %q after %d parts", text, m.parts)
	}
	s := m.sent[0]
	if _, ok := s.Media.(*tg.InputMediaUploadedPhoto); !ok || s.Message != "look" || len(s.Entities) != 1 {
		t.Fatalf("photo: %+v", s)
	}
	if p, _ := s.Peer.(*tg.InputPeerChannel); p == nil || p.ChannelID != 9 || p.AccessHash != 99 {
		t.Fatalf("peer: %+v", s.Peer)
	}
	if r, _ := s.ReplyTo.(*tg.InputReplyToMessage); r == nil || r.ReplyToMsgID != 5 {
		t.Fatalf("reply: %+v", s.ReplyTo)
	}

	// Any other file goes as a document with its name and type, the text not needed.
	if text, err = act("send", map[string]string{"chat": "-1000000000009", "file": doc}); err != nil {
		t.Fatal(err)
	}
	d, ok := m.sent[1].Media.(*tg.InputMediaUploadedDocument)
	if !ok || !strings.HasPrefix(d.MimeType, "text/plain") || d.ForceFile || m.sent[1].Message != "" {
		t.Fatalf("document: %+v", m.sent[1].Media)
	}
	if a, _ := d.Attributes[0].(*tg.DocumentAttributeFilename); a == nil || a.FileName != "report.txt" {
		t.Fatalf("name: %+v", d.Attributes)
	}
	if text != "Sent the file report.txt to Team, message 402" {
		t.Fatalf("result: %q", text)
	}

	// A picture asked as a file stays uncompressed.
	if _, err = act("send", map[string]string{"chat": "-1000000000009", "file": pic, "as": "file"}); err != nil {
		t.Fatal(err)
	}
	if d, ok := m.sent[2].Media.(*tg.InputMediaUploadedDocument); !ok || !d.ForceFile || d.MimeType != "image/png" {
		t.Fatalf("as file: %+v", m.sent[2].Media)
	}

	// A picture Telegram refuses as a photo goes as a file, from the same upload.
	m.refusePhoto, m.sent = true, nil
	if text, err = act("note", map[string]string{"file": pic, "text": "for later"}); err != nil {
		t.Fatal(err)
	}
	if len(m.sent) != 2 {
		t.Fatalf("sends: %d", len(m.sent))
	}
	if _, ok := m.sent[0].Peer.(*tg.InputPeerSelf); !ok {
		t.Fatalf("note peer: %+v", m.sent[0].Peer)
	}
	ph := m.sent[0].Media.(*tg.InputMediaUploadedPhoto)
	d2, ok := m.sent[1].Media.(*tg.InputMediaUploadedDocument)
	if !ok || !d2.ForceFile || d2.File != ph.File || m.sent[1].Message != "for later" {
		t.Fatalf("fallback: %+v", m.sent[1].Media)
	}
	if !strings.HasSuffix(text, "to Saved Messages, message 402") {
		t.Fatalf("result: %q", text)
	}

	// An MP4 video goes as a streamable video by default, and as a document when asked as a file.
	vid := filepath.Join(dir, "clip.mp4")
	if err := os.WriteFile(vid, []byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.sent = nil
	if text, err = act("send", map[string]string{"chat": "-1000000000009", "file": vid, "text": "vlog"}); err != nil {
		t.Fatal(err)
	}
	if text != "Sent the video clip.mp4 to Team, message 401" {
		t.Fatalf("video result: %q", text)
	}
	dv, ok := m.sent[0].Media.(*tg.InputMediaUploadedDocument)
	if !ok || dv.ForceFile || dv.MimeType != "video/mp4" {
		t.Fatalf("video doc: %+v", m.sent[0].Media)
	}
	va, _ := dv.Attributes[0].(*tg.DocumentAttributeVideo)
	if va == nil || !va.SupportsStreaming {
		t.Fatalf("video attr: %+v", dv.Attributes)
	}
	if _, err = act("send", map[string]string{"chat": "-1000000000009", "file": vid, "as": "file"}); err != nil {
		t.Fatal(err)
	}
	df, ok := m.sent[1].Media.(*tg.InputMediaUploadedDocument)
	if !ok || !df.ForceFile {
		t.Fatalf("video as file: %+v", m.sent[1].Media)
	}
	for _, a := range df.Attributes {
		if _, isVid := a.(*tg.DocumentAttributeVideo); isVid {
			t.Fatalf("video as file should not carry DocumentAttributeVideo: %+v", df.Attributes)
		}
	}
}

func TestSendFileRefusals(t *testing.T) {
	in := instance(t, nil, nil)
	bookOf(in).learn(nil, []tg.ChatClass{&tg.Channel{ID: 9, AccessHash: 99, Title: "Team", Megagroup: true, Photo: &tg.ChatPhotoEmpty{}}})
	m := &mediaFake{}
	f := m.tg()
	live(t, in, f)
	dir := t.TempDir()
	pic := filepath.Join(dir, "cat.png")
	writePNG(t, pic)
	secret := filepath.Join(dir, ".ssh", "id_ed25519")
	_ = os.MkdirAll(filepath.Dir(secret), 0o700)
	_ = os.WriteFile(secret, []byte("PRIVATE KEY"), 0o600)
	dotfile := filepath.Join(dir, ".env")
	_ = os.WriteFile(dotfile, []byte("TOKEN=1"), 0o600)
	link := filepath.Join(dir, "innocent.png")
	_ = os.Symlink(secret, link)
	empty := filepath.Join(dir, "empty.txt")
	_ = os.WriteFile(empty, nil, 0o600)
	notes := filepath.Join(dir, "notes.txt")
	_ = os.WriteFile(notes, []byte("words"), 0o600)

	for name, args := range map[string]map[string]string{
		"relative":       {"file": "cat.png"},
		"missing":        {"file": filepath.Join(dir, "nope.png")},
		"a folder":       {"file": dir},
		"hidden folder":  {"file": secret},
		"hidden file":    {"file": dotfile},
		"link to hidden": {"file": link},
		"empty":          {"file": empty},
		"long caption":   {"file": pic, "text": strings.Repeat("a", captionMax+1)},
		"nothing":        {},
		"as alone":       {"text": "hi", "as": "file"},
		"bad as":         {"file": pic, "as": "sticker"},
		"txt as photo":   {"file": notes, "as": "photo"},
		"txt as video":   {"file": notes, "as": "video"},
	} {
		args["chat"] = "-1000000000009"
		if _, err := (accountConn{}).Act(context.Background(), in, "send", args); err == nil {
			t.Errorf("%s: sent", name)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("refused sends reached Telegram: %d calls", len(f.calls))
	}

	// harnessly's own folders of pictures are hidden too, and a file is still sent from them.
	store := filepath.Join(dir, ".harnessly", "images", "job1")
	_ = os.MkdirAll(store, 0o700)
	drawn := filepath.Join(store, "1.png")
	writePNG(t, drawn)
	defer SetMediaDirs()
	SetMediaDirs(filepath.Join(dir, ".harnessly", "images"))
	if _, err := (accountConn{}).Act(context.Background(), in, "send", map[string]string{"chat": "-1000000000009", "file": drawn}); err != nil {
		t.Fatalf("a drawn picture: %v", err)
	}
	// …but not the rest of harnessly's folder.
	if _, err := (accountConn{}).Act(context.Background(), in, "send", map[string]string{"chat": "-1000000000009", "file": secret}); err == nil {
		t.Fatal("a key beside the pictures was sent")
	}
}

func TestSpecTakesAFile(t *testing.T) {
	for _, a := range (accountConn{}).Spec().Actions {
		if a.Name != "send" && a.Name != "note" {
			continue // a poll and a delete carry no file
		}
		has := map[string]bool{}
		for _, arg := range a.Args {
			has[arg.Name] = true
			if arg.Name == "text" && arg.Required {
				t.Errorf("%s: text is required, a photo alone cannot be sent", a.Name)
			}
		}
		if !has["file"] || !has["as"] || !has["text"] {
			t.Errorf("%s: %+v", a.Name, a.Args)
		}
	}
}
