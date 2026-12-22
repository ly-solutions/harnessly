package designrender

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

// The board check and the exports of a project whose machine is off (docs/hub/render-worker.md). The worker
// takes a copy of the project from the store at the job's revision (BundlePath), runs the machine's own check or export
// on it and sends the result back: the check's folder as a gzipped tar, or the export's file. The hub keeps it as a blob
// of the space's thumbs collection and its sha in the job, and answers the person's page from there.

// BundlePath is the worker's route for the copy of a check's or an export's project.
const BundlePath = "/agent/render/bundle"

// ProgressPath is the worker's route to say which slide an export is at; its answer says whether to go on.
const ProgressPath = "/agent/render/progress"

// KindCheck is a check of a project's boards; the job's board is "*" for all of them, or the boards asked for, one a
// line.
const KindCheck = "check"

// KindExport is an export of a project; the job's board is "<format>\n<recording>\n<board>".
const KindExport = "export"

// MaxResultBytes caps what a worker sends back of a check or an export.
const MaxResultBytes = 512 << 20

// ErrNoWorker: the hub has no worker that runs checks and exports.
var ErrNoWorker = errors.New("designrender: no render worker for checks and exports")

func isWork(kind string) bool { return kind == KindCheck || kind == KindExport }

// leaseOf is how long a claimed job of a kind is the worker's: a check of many boards and a video take minutes.
func leaseOf(kind string) time.Duration {
	switch kind {
	case KindCheck:
		return 20 * time.Minute
	case KindExport:
		return 45 * time.Minute
	}
	return leaseFor
}

// Bundle writes a project at a revision as the worker lays it out: a gzipped tar of library/<project>/… and of the
// project's kit under kits/<kit>/….
type Bundle func(ctx context.Context, spaceID, project string, rev int64, w io.Writer) error

// UseBundles gives the queue the copies of projects: without them no check or export is queued.
func (s *Service) UseBundles(b Bundle) {
	if s != nil {
		s.bundle = b
	}
}

// Works tells whether the hub's worker runs checks and exports.
func (s *Service) Works() bool { return s != nil && s.bundle != nil }

// Work is a check's or an export's job as the hub answers about it.
type Work struct {
	ID          string
	Kind        string
	Board       string
	State       string // queued, claimed, done or failed
	Error       string
	Result      string // the sha of the result's blob, when done
	Disposition string // the export's Content-Disposition, when done
	Note        string // what the export's file goes without, worded for the person, when done
	Slide       int    // the slide a claimed export is at, from 1, of Slides; 0 when it said none
	Slides      int
	Canceled    bool // a person stopped it: it is failed
	Rev         int64
	Created     int64 // unix ms
	Updated     int64 // unix ms

	// waiters are the people who asked for the job and may leave it, by when each was last heard (unix ms).
	waiters map[string]int64
}

// waiterGone is how long a waiter may be silent: a page asks about its export every second, one in the background once a
// minute. waiterHeard is how often it is written down.
const (
	waiterGone  = 2 * time.Minute
	waiterHeard = 20 * time.Second
)

const workColumns = `id, kind, board, state, error, result, disposition, note, slide, slides, canceled, waiters, rev, created_ms, updated_ms`

func scanWork(row interface{ Scan(...any) error }) (Work, error) {
	var w Work
	var result, disposition, note, waiters sql.NullString
	var slide, slides, canceled sql.NullInt64
	err := row.Scan(&w.ID, &w.Kind, &w.Board, &w.State, &w.Error, &result, &disposition, &note, &slide, &slides, &canceled, &waiters, &w.Rev, &w.Created, &w.Updated)
	w.Result, w.Disposition, w.Note, w.Canceled = result.String, disposition.String, note.String, canceled.Int64 != 0
	w.Slide, w.Slides = int(slide.Int64), int(slides.Int64)
	if waiters.String != "" {
		_ = json.Unmarshal([]byte(waiters.String), &w.waiters)
	}
	return w, err
}

func (w Work) active() bool { return w.State == "queued" || w.State == "claimed" }

// waitersText is how the waiters are kept; the same people at the same times are the same text.
func waitersText(waiters map[string]int64) string {
	if len(waiters) == 0 {
		return ""
	}
	raw, _ := json.Marshal(waiters)
	return string(raw)
}

// await counts who among those who wait for a job that has not ended, as heard now.
func (s *Service) await(ctx context.Context, w Work, who string) error {
	for range 5 {
		if who == "" || !w.active() {
			return nil
		}
		was := waitersText(w.waiters)
		next := map[string]int64{who: s.now().UnixMilli()}
		for other, heard := range w.waiters {
			if other != who {
				next[other] = heard
			}
		}
		res, err := s.db.Exec(ctx, `UPDATE design_render_jobs SET waiters = ? WHERE id = ? AND COALESCE(waiters, '') = ?`, waitersText(next), w.ID, was)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
		// Somebody else came or left meanwhile.
		w, err = scanWork(s.db.QueryRow(ctx, `SELECT `+workColumns+` FROM design_render_jobs WHERE id = ?`, w.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return errBusy
}

// errBusy: a job's waiters came and went faster than they could be written down.
var errBusy = errors.New("designrender: the job is busy")

// Run queues a check or an export (j.Kind, its arguments in j.Board) of a project at a revision and returns its job: the
// one already queued, running or done with the same arguments at the same revision, or a failed one queued again. One
// that was stopped comes back under another id: its worker may not know yet, and what it still sends is of nobody.
func (s *Service) Run(ctx context.Context, j Job) (Work, error) {
	if !s.Works() {
		return Work{}, ErrNoWorker
	}
	if !isWork(j.Kind) {
		return Work{}, errors.New("designrender: not a check or an export")
	}
	if err := s.Want(ctx, j); err != nil {
		return Work{}, err
	}
	res, err := s.db.Exec(ctx, `UPDATE design_render_jobs SET id = CASE WHEN canceled = 1 THEN ? ELSE id END, state = 'queued',
		attempts = 0, error = '', result = NULL, disposition = NULL, note = NULL, slide = 0, slides = 0, canceled = 0, waiters = NULL, lease_ms = 0,
		updated_ms = ? WHERE space_id = ? AND project_id = ? AND board = ? AND kind = ?
		AND rev = ? AND state = 'failed'`, newID(), s.now().UnixMilli(), j.SpaceID, j.Project, j.Board, j.Kind, j.Rev)
	if err != nil {
		return Work{}, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.nudge()
	}
	w, err := scanWork(s.db.QueryRow(ctx, `SELECT `+workColumns+` FROM design_render_jobs WHERE space_id = ? AND project_id = ?
		AND board = ? AND kind = ? AND rev = ?`, j.SpaceID, j.Project, j.Board, j.Kind, j.Rev))
	if errors.Is(err, sql.ErrNoRows) {
		return Work{}, errors.New("designrender: the job was dropped as it was queued")
	}
	if err != nil {
		return Work{}, err
	}
	return w, s.await(ctx, w, j.Who)
}

// Last is the newest check or export of a project; false when there is none (none was asked for in a day).
func (s *Service) Last(ctx context.Context, spaceID, project, kind string) (Work, bool, error) {
	if s == nil {
		return Work{}, false, nil
	}
	w, err := scanWork(s.db.QueryRow(ctx, `SELECT `+workColumns+` FROM design_render_jobs WHERE space_id = ? AND project_id = ?
		AND kind = ? ORDER BY updated_ms DESC LIMIT 1`, spaceID, project, kind))
	if errors.Is(err, sql.ErrNoRows) {
		return Work{}, false, nil
	}
	return w, err == nil, err
}

// WorkOf is a check or an export of a project by its id; false when there is none.
func (s *Service) WorkOf(ctx context.Context, spaceID, project, kind, id string) (Work, bool, error) {
	if s == nil || id == "" {
		return Work{}, false, nil
	}
	w, err := scanWork(s.db.QueryRow(ctx, `SELECT `+workColumns+` FROM design_render_jobs WHERE id = ? AND space_id = ?
		AND project_id = ? AND kind = ?`, id, spaceID, project, kind))
	if errors.Is(err, sql.ErrNoRows) {
		return Work{}, false, nil
	}
	return w, err == nil, err
}

// Follow is WorkOf for one who waits for the job: who is known to be still there (Cancel).
func (s *Service) Follow(ctx context.Context, spaceID, project, kind, id, who string) (Work, bool, error) {
	w, ok, err := s.WorkOf(ctx, spaceID, project, kind, id)
	if heard, waits := w.waiters[who]; ok && waits && s.now().UnixMilli()-heard >= waiterHeard.Milliseconds() {
		if err := s.await(ctx, w, who); err != nil {
			s.log.Warn("designrender: a waiter of a job was not written down", "error", err)
		}
	}
	return w, ok, err
}

// Cancel is one who waits for a check or an export and needs it no more: a job that waits or runs is stopped, unless
// somebody else waits for it. It gives the job as it is then, one that ended as it ended; false when there is none. Its
// worker learns of a stop at its next word about the slide it is at (ServeProgress).
func (s *Service) Cancel(ctx context.Context, spaceID, project, kind, id, who string) (Work, bool, error) {
	for range 5 {
		w, ok, err := s.WorkOf(ctx, spaceID, project, kind, id)
		if err != nil || !ok || !w.active() {
			return w, ok, err
		}
		now := s.now().UnixMilli()
		was, next := waitersText(w.waiters), map[string]int64{}
		for other, heard := range w.waiters {
			if other != who && now-heard < waiterGone.Milliseconds() {
				next[other] = heard
			}
		}
		set, args := `state = 'failed', canceled = 1, error = 'canceled', lease_ms = 0, updated_ms = ?`, []any{now}
		if len(next) > 0 {
			set, args = `waiters = ?`, []any{waitersText(next)}
		}
		res, err := s.db.Exec(ctx, `UPDATE design_render_jobs SET `+set+` WHERE id = ? AND state IN ('queued', 'claimed')
			AND COALESCE(waiters, '') = ?`, append(args, id, was)...)
		if err != nil {
			return Work{}, false, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return s.WorkOf(ctx, spaceID, project, kind, id)
		}
	}
	return Work{}, false, errBusy
}

// ServeProgress is POST ProgressPath?id=<job>[&slide=<n>&slides=<of>]: a claimed job is at that slide; 409 when the job
// is no longer the worker's, which then stops it and sends nothing.
func (s *Service) ServeProgress(w http.ResponseWriter, r *http.Request) error {
	if !s.authorized(r) {
		return httpx.New(http.StatusUnauthorized, "unauthorized", "Нужен токен воркера рендера")
	}
	q := r.URL.Query()
	slide, _ := strconv.Atoi(q.Get("slide"))
	slides, _ := strconv.Atoi(q.Get("slides"))
	if slide < 1 || slides < slide || slides > 100000 {
		slide, slides = 0, 0
	}
	res, err := s.db.Exec(r.Context(), `UPDATE design_render_jobs SET slide = ?, slides = ? WHERE id = ? AND state = 'claimed'`,
		slide, slides, q.Get("id"))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return httpx.Conflict("not_claimed", "Задача остановлена")
	}
	httpx.NoContent(w)
	return nil
}

// OpenResult opens the result of a done check or export.
func (s *Service) OpenResult(ctx context.Context, spaceID, sha string) (io.ReadCloser, error) {
	if s == nil || sha == "" {
		return nil, os.ErrNotExist
	}
	room, err := s.thumbs(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	return room.OpenBlob(ctx, sha)
}

// ServeBundle is GET BundlePath?id=<job>: the copy of the project of a claimed check or export.
func (s *Service) ServeBundle(w http.ResponseWriter, r *http.Request) error {
	if !s.authorized(r) {
		return httpx.New(http.StatusUnauthorized, "unauthorized", "Нужен токен воркера рендера")
	}
	if s.bundle == nil {
		return httpx.New(http.StatusNotFound, "not_found", "Копий проектов хаб не даёт")
	}
	ctx := r.Context()
	var spaceID, project, kind, state string
	var rev int64
	err := s.db.QueryRow(ctx, `SELECT space_id, project_id, kind, state, rev FROM design_render_jobs WHERE id = ?`,
		r.URL.Query().Get("id")).Scan(&spaceID, &project, &kind, &state, &rev)
	if errors.Is(err, sql.ErrNoRows) {
		return httpx.New(http.StatusNotFound, "not_found", "Задачи нет")
	}
	if err != nil {
		return err
	}
	if !isWork(kind) || state != "claimed" {
		return httpx.Conflict("not_claimed", "Задача не выдана воркеру")
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Cache-Control", "no-store")
	cw := &countingWriter{w: w}
	if err := s.bundle(ctx, spaceID, project, rev, cw); err != nil {
		if cw.n == 0 {
			return err
		}
		// Half sent: the worker's reading of the archive fails and it says so.
		s.log.Warn("designrender: a project's copy broke off", "project", project, "rev", rev, "error", err)
	}
	return nil
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// doneWork takes the result of a check (the check's folder, a gzipped tar) or of an export (its file, with the
// download's Content-Disposition in X-Render-Disposition and the note of what the file goes without, in base64, in
// X-Render-Note).
func (s *Service) doneWork(ctx context.Context, w http.ResponseWriter, r *http.Request, id string, j Job) error {
	f, err := os.CreateTemp("", "render-result-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, MaxResultBytes+1))
	if err != nil {
		return err
	}
	if n == 0 || n > MaxResultBytes {
		return httpx.Invalid("body", "Нужен результат до 512 МБ")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	var head [2]byte
	if _, err := io.ReadFull(f, head[:]); j.Kind == KindCheck && (err != nil || !bytes.Equal(head[:], []byte{0x1f, 0x8b})) {
		return httpx.Invalid("body", "Нужен архив проверки (gzip)")
	}
	disposition, note := "", ""
	if j.Kind == KindExport {
		note = noteOf(r.Header.Get("X-Render-Note"))
		disposition = r.Header.Get("X-Render-Disposition")
		if !strings.HasPrefix(disposition, "attachment") || len(disposition) > 1024 || strings.ContainsAny(disposition, "\r\n") {
			disposition = "attachment"
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	room, err := s.thumbs(ctx, j.SpaceID)
	if err != nil {
		return err
	}
	if err := room.PutBlob(ctx, sha, f); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `UPDATE design_render_jobs SET result = ?, disposition = ?, note = ? WHERE id = ? AND state = 'claimed'`, sha, disposition, note, id); err != nil {
		return err
	}
	return s.finish(ctx, w, id, "done", "")
}

// noteOf reads an export's note as the worker sends it: one line of text, at most a thousand characters.
func noteOf(header string) string {
	raw, err := base64.StdEncoding.DecodeString(header)
	if err != nil {
		return ""
	}
	note := []rune(strings.Join(strings.FieldsFunc(strings.ToValidUTF8(string(raw), ""), unicode.IsControl), " "))
	return string(note[:min(len(note), 1000)])
}
