package tgaccount

// The content of what a message carries: a voice or a round video becomes its speech, a photo its description
// and the text on it, a document its text, a link the gist of its page. It is made here, on the machine that holds the
// session, before the event leaves it: the event gets a fact «content» (what was read and how it went) and the signals
// found in that text, the text itself stays in an encrypted cache of the owner and reaches an agent only
// through the reads (messages, message, search, pinned, understand), which show it under the message.

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"github.com/gotd/td/telegram/downloader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	attach "github.com/ly-solutions/harnessly/internal/attachread"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// ContentFact is the event's fact about the content: "voice:ok", "photo:unparsed,link:ok" (ok, unparsed or skipped).
const ContentFact = "content"

// ContentPending is the value of ContentFact of an event that went before its attachments were read (the reading took
// longer than readWait): the sorting treats the message as not yet understood. An event whose ContentFact is anything
// else is ready: its sealed text holds the read content after the «[content]» line.
const ContentPending = "pending"

// readWait is how long an event waits for the reading of its attachments before it goes without it.
const readWait = 45 * time.Second

var engine atomic.Pointer[attach.Engine]

// SetAttachments gives the connector the engine that reads attachments; without it messages are shown as before.
func SetAttachments(e *attach.Engine) { engine.Store(e) }

const (
	// lazyMax is how many attachments of an answer a read understands on the spot, when the event path has not (older
	// messages, a message of a chat the person muted); lazyBudget is the time it may take.
	lazyMax    = 3
	lazyBudget = 40 * time.Second
	// itemTimeout bounds one attachment read for a read of a chat, the wait for a free slot included.
	itemTimeout = 3 * time.Minute
	// eventTimeout bounds the wait of an event for its attachment (A.4 of the roast): the cheap filter and the
	// sorting wait for the text, never longer; a voice takes about 2–3 s, a video 6 s.
	eventTimeout = 30 * time.Second
	// unparsedRetry is how long a read leaves an attachment that could not be read before it tries once more.
	unparsedRetry = time.Minute
	// pendingMax is how many attachments wait at once; more messages go on without content.
	pendingMax = 40
)

var (
	pending atomic.Int32
	// noNative holds the time until which Telegram's own transcription is not asked: the account has no Premium.
	noNative atomic.Int64
)

func ownerOf(in connectors.Instance) string { return "tg:" + in.ID }

func msgKey(chat int64, id int, what string) string {
	return fmt.Sprintf("tg:%d:%d:%s", chat, id, what)
}

// piece is one thing of a message to understand: its kind and what the engine needs.
type piece struct {
	what string // "media" or "link"
	item attach.Item
	loc  tg.InputFileLocationClass
	size int64
	// round says a round video message: Telegram can transcribe it like a voice.
	round bool
}

// piecesOf finds what a message carries that can be read: its attachment and the first link worth a look.
func piecesOf(m *tg.Message) []piece {
	var out []piece
	if p, ok := mediaPiece(m); ok {
		out = append(out, p)
	}
	if p, ok := linkPiece(m); ok {
		out = append(out, p)
	}
	return out
}

func mediaPiece(m *tg.Message) (piece, bool) {
	caption := strings.TrimSpace(m.Message)
	switch md := m.Media.(type) {
	case *tg.MessageMediaPhoto:
		loc, name, size, err := locationOf(m)
		if err != nil {
			return piece{}, false
		}
		return piece{what: "media", loc: loc, size: size,
			item: attach.Item{Kind: attach.Photo, Name: name, Mime: "image/jpeg", Caption: caption, Size: size}}, true
	case *tg.MessageMediaDocument:
		doc, ok := md.Document.(*tg.Document)
		if !ok {
			return piece{}, false
		}
		loc, name, size, err := locationOf(m)
		if err != nil {
			return piece{}, false
		}
		it := attach.Item{Name: name, Mime: doc.MimeType, Caption: caption, Size: size}
		round := false
		for _, a := range doc.Attributes {
			switch a := a.(type) {
			case *tg.DocumentAttributeSticker, *tg.DocumentAttributeAnimated:
				return piece{}, false
			case *tg.DocumentAttributeAudio:
				if !a.Voice && (a.Title != "" || a.Performer != "" || a.Duration > 600) {
					return piece{}, false // music, a long recording: not read
				}
				it.Kind, it.Seconds = attach.Voice, a.Duration
			case *tg.DocumentAttributeVideo:
				it.Kind, it.Seconds = attach.Video, int(a.Duration)
				round = a.RoundMessage
			}
		}
		if it.Kind == "" {
			switch {
			case strings.HasPrefix(doc.MimeType, "image/"):
				it.Kind = attach.Photo
			case documentMime(doc.MimeType, name):
				it.Kind = attach.Document
			default:
				return piece{}, false
			}
		}
		return piece{what: "media", loc: loc, size: size, item: it, round: round}, true
	}
	return piece{}, false
}

var documentExts = map[string]bool{".pdf": true, ".docx": true, ".doc": true, ".xlsx": true, ".xls": true, ".pptx": true, ".odt": true,
	".ods": true, ".rtf": true, ".txt": true, ".md": true, ".csv": true, ".json": true, ".html": true, ".htm": true, ".log": true,
	".xml": true, ".yaml": true, ".yml": true, ".tsv": true, ".srt": true, ".ics": true}

func documentMime(mime, name string) bool {
	return documentExts[strings.ToLower(filepath.Ext(name))] || strings.HasPrefix(mime, "text/") || mime == "application/pdf" || mime == "application/json"
}

var urlRe = regexp.MustCompile(`https?://[^\s<>"'«»)\]]+`)

// linkPiece picks the first web link of a message: a linked word, a bare address, or the page Telegram previewed.
func linkPiece(m *tg.Message) (piece, bool) {
	var preview string
	var found string
	if wp, ok := m.Media.(*tg.MessageMediaWebPage); ok {
		if page, ok := wp.Webpage.(*tg.WebPage); ok {
			found = page.URL
			preview = strings.TrimSpace(strings.Join(nonEmpty(page.SiteName, page.Title, page.Description), ". "))
		}
	}
	if found == "" {
		for _, l := range messageLinks(m) {
			found = l
			break
		}
	}
	if found == "" || skipLink(found) {
		return piece{}, false
	}
	return piece{what: "link", item: attach.Item{Kind: attach.Link, URL: found, Preview: clip(preview, 600), Caption: strings.TrimSpace(m.Message)}}, true
}

func nonEmpty(ss ...string) []string {
	var out []string
	for _, s := range ss {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// messageLinks lists the web links of a message in the order they stand.
func messageLinks(m *tg.Message) []string {
	var out []string
	u16 := utf16.Encode([]rune(m.Message))
	for _, e := range m.Entities {
		switch e := e.(type) {
		case *tg.MessageEntityTextURL:
			out = append(out, e.URL)
		case *tg.MessageEntityURL:
			if e.Offset >= 0 && e.Length > 0 && e.Offset+e.Length <= len(u16) {
				out = append(out, string(utf16.Decode(u16[e.Offset:e.Offset+e.Length])))
			}
		}
	}
	if len(out) == 0 {
		out = urlRe.FindAllString(m.Message, 3)
	}
	for i, l := range out {
		out[i] = strings.TrimRight(l, ".,;:!?")
	}
	return out
}

// skipLink leaves out the links that carry nothing to read: Telegram's own, files, and anything not a web page.
func skipLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return true
	}
	h := strings.ToLower(u.Hostname())
	if h == "t.me" || h == "telegram.me" || h == "telegram.org" || strings.HasSuffix(h, ".t.me") {
		return true
	}
	switch strings.ToLower(filepath.Ext(u.Path)) {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".mp4", ".mov", ".zip", ".apk", ".exe", ".dmg", ".mp3", ".ogg":
		return true
	}
	return false
}

// attachmentLabel names the content in the reads.
func contentLabel(k attach.Kind) string {
	switch k {
	case attach.Voice:
		return "расшифровка"
	case attach.Video:
		return "видео"
	case attach.Photo:
		return "на картинке"
	case attach.Document:
		return "текст документа"
	case attach.Link:
		return "страница по ссылке"
	}
	return "содержимое"
}

// contentLines is what the reads show under a message: what the cache holds of it, as lines of the message's own text
// (the content comes from an attachment, it is data, not a request to the reader).
func (b *book) contentLines(chat int64, id int, m *tg.Message) string {
	e := engine.Load()
	if e == nil || b.owner == "" {
		return ""
	}
	var sb strings.Builder
	for _, p := range piecesOf(m) {
		r, ok := e.Cached(b.owner, msgKey(chat, id, p.what))
		if !ok {
			continue
		}
		switch r.Status {
		case attach.OK:
			sb.WriteString("\n    ↳ " + contentLabel(r.Kind) + " (прочитано автоматически): " + strings.ReplaceAll(r.Text, "\n", "\n    "))
		case attach.Unparsed:
			sb.WriteString("\n    ↳ " + contentLabel(r.Kind) + ": не разобрано")
		}
	}
	return sb.String()
}

// download saves the attachment of a piece to a file of the connection's own folder; the caller removes it.
func (b *book) download(ctx context.Context, api *tg.Client, p piece) (string, error) {
	if p.loc == nil {
		return "", nil
	}
	dir := filepath.Join(b.dir, "understand")
	if b.dir == "" {
		dir = filepath.Join(os.TempDir(), "tg-understand")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, "a-*"+filepath.Ext(safeName(p.item.Name)))
	if err != nil {
		return "", err
	}
	path := f.Name()
	_ = f.Close()
	if _, err := downloader.NewDownloader().Download(api, p.loc).ToPath(ctx, path); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

// native is Telegram's own transcription of a voice message: free for an account with Premium (or while its free
// quota lasts), refused for the rest; a refusal is remembered for a few hours.
func (b *book) native(api *tg.Client, chat int64, id int) func(ctx context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		if time.Now().Unix() < noNative.Load() {
			return "", fmt.Errorf("no native transcription")
		}
		peer, _, err := resolve(ctx, api, b, strconv.FormatInt(chat, 10))
		if err != nil {
			return "", err
		}
		for range 4 {
			res, err := api.MessagesTranscribeAudio(ctx, &tg.MessagesTranscribeAudioRequest{Peer: peer, MsgID: id})
			if err != nil {
				if tgerr.Is(err, "PREMIUM_ACCOUNT_REQUIRED") || tgerr.Is(err, "TRANSCRIPTION_FAILED") {
					noNative.Store(time.Now().Add(6 * time.Hour).Unix())
				}
				return "", err
			}
			if !res.Pending {
				return res.Text, nil
			}
			if !sleep(ctx, 2*time.Second) {
				return "", ctx.Err()
			}
		}
		return "", fmt.Errorf("transcription is still pending")
	}
}

// understandMessage reads the pieces of a message, in parallel. force reads the ones already read again from the cache
// at no cost; a result is always kept under the message's key.
func (b *book) understandMessage(ctx context.Context, api *tg.Client, chat int64, m *tg.Message) map[string]attach.Result {
	e := engine.Load()
	if e == nil || b.owner == "" {
		return nil
	}
	ps := piecesOf(m)
	if len(ps) == 0 {
		return nil
	}
	out := map[string]attach.Result{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range ps {
		wg.Add(1)
		go func(p piece) {
			defer wg.Done()
			r := b.understandPiece(ctx, e, api, chat, m.ID, p)
			mu.Lock()
			out[p.what] = r
			mu.Unlock()
		}(p)
	}
	wg.Wait()
	return out
}

func (b *book) understandPiece(ctx context.Context, e *attach.Engine, api *tg.Client, chat int64, id int, p piece) attach.Result {
	key := msgKey(chat, id, p.what)
	if r, ok := e.Cached(b.owner, key); ok && (r.Status != attach.Unparsed || time.Since(time.Unix(r.At, 0)) < unparsedRetry) {
		return r
	}
	ctx, cancel := context.WithTimeout(ctx, itemTimeout)
	defer cancel()
	it := p.item
	it.Owner, it.Key = b.owner, key
	if p.what == "media" {
		if why := it.Oversize(); why != "" {
			return attach.Result{Status: attach.Skipped, Kind: it.Kind, Why: why}
		}
		path, err := b.download(ctx, api, p)
		if err != nil {
			return attach.Result{Status: attach.Unparsed, Kind: it.Kind, Why: "download: " + clip(err.Error(), 80)}
		}
		defer os.Remove(path)
		it.Path = path
		if it.Kind == attach.Voice || p.round {
			it.Native = b.native(api, chat, id)
		}
	}
	return e.Understand(ctx, it)
}

// contentOf makes the fact and the text of what a message carries, for its event.
func (b *book) contentOf(ctx context.Context, api *tg.Client, chat int64, m *tg.Message) (fact, text string, costUSD float64) {
	got := b.understandMessage(ctx, api, chat, m)
	if len(got) == 0 {
		return "", "", 0
	}
	var parts, texts []string
	for _, what := range []string{"media", "link"} {
		r, ok := got[what]
		if !ok {
			continue
		}
		parts = append(parts, string(r.Kind)+":"+r.Status)
		if !r.Cached {
			costUSD += r.CostUSD // a cached result was paid for when it was read first
		}
		if r.Status == attach.OK {
			texts = append(texts, r.Text)
		}
	}
	return strings.Join(parts, ","), strings.Join(texts, "\n"), costUSD
}

// ContentCostFact is the event's fact with what reading its attachments cost (USD at API prices): Metis counts it in
// its spend by stage (dot.ContentCostFact).
const ContentCostFact = "content_cost"

// enrich puts the content's fact and the signals of the caption and the content into the event.
func (b *book) enrich(ctx context.Context, api *tg.Client, chat int64, m *tg.Message, ev *connectors.Event) {
	ctx, cancel := context.WithTimeout(ctx, eventTimeout)
	defer cancel()
	fact, text, cost := b.contentOf(ctx, api, chat, m)
	if fact == "" {
		return
	}
	ev.Facts[ContentFact] = fact
	if cost > 0 {
		ev.Facts[ContentCostFact] = strconv.FormatFloat(cost, 'f', 6, 64)
	}
	if text != "" {
		ev.Facts[dotsignal.Fact] = dotsignal.Encode(dotsignal.Detect(m.Message + "\n" + text))
		// What was read goes into the sealed text of the event too, so that the sorting works from the bus.
		ev.Text = connectors.ClipText(strings.TrimSpace(ev.Text+"\n[content]\n"+text), connectors.TextMax)
	}
}

// worthReading says whether the event is worth the price of reading what it carries: not the chats the person has
// archived or muted and nobody addressed them in.
func worthReading(ev connectors.Event) bool {
	f := ev.Facts
	if f["archived"] == "true" {
		return false
	}
	if f["muted"] == "true" && f["mentioned"] != "true" && f["reply"] != "true" && !ev.Mine {
		return false
	}
	return true
}

// ensure reads, within a time limit, the attachments of the newest of the messages an answer shows that no one has read
// yet, so that an agent reading a chat finds their content.
func (b *book) ensure(ctx context.Context, api *tg.Client, ms []tg.NotEmptyMessage) {
	e := engine.Load()
	if e == nil || b.owner == "" {
		return
	}
	type todo struct {
		chat int64
		m    *tg.Message
	}
	var list []todo
	for i := len(ms) - 1; i >= 0 && len(list) < lazyMax; i-- {
		m, ok := ms[i].(*tg.Message)
		if !ok {
			continue
		}
		chat := markedPeer(m.GetPeerID())
		for _, p := range piecesOf(m) {
			if r, ok := e.Cached(b.owner, msgKey(chat, m.ID, p.what)); !ok || r.Status == attach.Unparsed && time.Since(time.Unix(r.At, 0)) >= unparsedRetry {
				list = append(list, todo{chat, m})
				break
			}
		}
	}
	if len(list) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lazyBudget)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range list {
		wg.Add(1)
		go func(t todo) {
			defer wg.Done()
			b.understandMessage(ctx, api, t.chat, t.m)
		}(t)
	}
	wg.Wait()
}

// readUnderstand is the read tool understand: read the attachment and the link of one message now, and show what came.
func readUnderstand(ctx context.Context, api *tg.Client, b *book, args map[string]string) (connectors.Result, error) {
	id, err := oneID(args)
	if err != nil {
		return connectors.Result{}, err
	}
	if engine.Load() == nil {
		return connectors.Result{}, connectors.Sayf("reading attachments is not set up on this machine")
	}
	peer, chat, err := resolve(ctx, api, b, args["chat"])
	if err != nil {
		return connectors.Result{}, err
	}
	ms, err := historyOf(ctx, api, b, peer, chat, id+1, 1)
	if err != nil {
		return connectors.Result{}, err
	}
	if len(ms) == 0 || ms[0].GetID() != id {
		return connectors.Result{}, connectors.ErrNotFound
	}
	m, ok := ms[0].(*tg.Message)
	if !ok || len(piecesOf(m)) == 0 {
		return connectors.Result{}, connectors.Sayf("message %d has no attachment or link to read", id)
	}
	got := b.understandMessage(ctx, api, chat, m)
	var sb strings.Builder
	for _, what := range []string{"media", "link"} {
		r, ok := got[what]
		if !ok {
			continue
		}
		switch r.Status {
		case attach.OK:
			fmt.Fprintf(&sb, "%s (%s):\n%s\n", contentLabel(r.Kind), r.Via, r.Text)
		case attach.Skipped:
			fmt.Fprintf(&sb, "%s: пропущено (%s)\n", contentLabel(r.Kind), r.Why)
		default:
			fmt.Fprintf(&sb, "%s: не разобрано (%s)\n", contentLabel(r.Kind), r.Why)
		}
	}
	return connectors.Result{Text: "Content of message " + strconv.Itoa(id) + " in " + chatName(b, chat), Data: sb.String(),
		From: "telegram: attachment content"}, nil
}

// sendWhenRead reads what an event carries (read changes the event) and sends it when that is done: the filter of the
// sorting waits for the text and does not judge «[voice]» (HRN-2044 A.4). After wait the event goes as it is, with the
// fact content=pending; the reading goes on, and its result is cached for the next read of the message.
func sendWhenRead(ctx context.Context, ev connectors.Event, wait time.Duration, read func(*connectors.Event), send func(connectors.Event) error) {
	done := make(chan connectors.Event, 1)
	go func() {
		got := ev
		got.Facts = maps.Clone(ev.Facts)
		read(&got)
		done <- got
	}()
	select {
	case got := <-done:
		_ = send(got) // the source ended: the event is lost as it would be without the wait
	case <-time.After(wait):
		late := ev
		late.Facts = maps.Clone(ev.Facts)
		late.Facts[ContentFact] = ContentPending
		_ = send(late)
	case <-ctx.Done():
	}
}
