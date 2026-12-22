package design

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// A deck's exports: a job per file, run one at a time on the machine by the exporter registered for its format
// (RegisterDeckExporter), its file kept under DeckExportsDir for a day. A job lives in memory, keyed by project and id.
// A machine that lacks what the format needs (Chrome, ffmpeg) fails the job at once with a reason in words.

const (
	deckJobTTL     = 24 * time.Hour
	deckJobTimeout = 40 * time.Minute
	deckJobKeep    = 200
	// deckWaiterGone is how long a waiter may be silent: a page asks about its export every second, one in the background
	// once a minute.
	deckWaiterGone = 2 * time.Minute
)

// deckJob is a job as kept: the answer's shape plus what the runner needs.
type deckJob struct {
	DeckExportJob
	artifact string
	rec      string
	board    string
	view     *BoardView
	publish  bool
	path     string
	ext      string
	made     time.Time
	// stop ends the job: its browser, its ffmpeg and its place in the line go.
	stop context.CancelCauseFunc
	// waiters are those who asked for the job and may leave it, by when each was last heard.
	waiters map[string]time.Time
	// What the note is made of.
	lacks []deckLacks
	notes []string
}

type deckJobs struct {
	mu   sync.Mutex
	jobs map[string]*deckJob
}

var (
	deckJobStates sync.Map
	// The machine runs one job at a time, whatever the project, in the order they were made.
	deckTurnMu   sync.Mutex
	deckTurnBusy bool
	deckTurnWait []chan struct{}
)

// deckTurn takes a place in the line; the channel closes when it is the job's turn. deckTurnDone gives the turn on.
func deckTurn() chan struct{} {
	deckTurnMu.Lock()
	defer deckTurnMu.Unlock()
	ch := make(chan struct{})
	if !deckTurnBusy {
		deckTurnBusy = true
		close(ch)
		return ch
	}
	deckTurnWait = append(deckTurnWait, ch)
	return ch
}

func deckTurnDone() {
	deckTurnMu.Lock()
	defer deckTurnMu.Unlock()
	if len(deckTurnWait) == 0 {
		deckTurnBusy = false
		return
	}
	next := deckTurnWait[0]
	deckTurnWait = deckTurnWait[1:]
	close(next)
}

// deckTurnLeave gives up a place in the line; false when the turn has already come (it is then to be given on).
func deckTurnLeave(ch chan struct{}) bool {
	deckTurnMu.Lock()
	defer deckTurnMu.Unlock()
	at := slices.Index(deckTurnWait, ch)
	if at >= 0 {
		deckTurnWait = slices.Delete(deckTurnWait, at, at+1)
	}
	return at >= 0
}

// errDeckCanceled is why a job ended that a person stopped.
var errDeckCanceled = errors.New("the export was canceled")

func (l *Library) deckJobs() *deckJobs {
	if s, ok := deckJobStates.Load(l); ok {
		return s.(*deckJobs)
	}
	s, _ := deckJobStates.LoadOrStore(l, &deckJobs{jobs: map[string]*deckJob{}})
	return s.(*deckJobs)
}

func jobKey(artifact, id string) string { return artifact + "/" + id }

func (j *deckJob) snapshot() DeckExportJob {
	out := j.DeckExportJob
	if j.File != nil {
		f := *j.File
		out.File = &f
	}
	if j.Error != nil {
		e := *j.Error
		out.Error = &e
	}
	return out
}

// deckBinary is whether the machine has what an exporter needs.
func (l *Library) deckBinary(need string) error {
	switch need {
	case "chrome":
		if l.findChrome() == "" {
			return errNoChrome()
		}
	case "ffmpeg":
		if DeckFFmpeg() == "" {
			return errors.New(locale.Pick("ffmpeg is not installed on this machine", "На машине нет ffmpeg"))
		}
	default:
		if _, err := exec.LookPath(need); err != nil {
			return errors.New(need + locale.Pick(" is not installed on this machine", ": на машине этого нет"))
		}
	}
	return nil
}

// StartDeckExport makes the job of a format and starts it (or joins the one already queued or running for the same
// project, format and recording). publish also keeps a finished PDF as the file guests may read.
func (l *Library) StartDeckExport(artifact string, format DeckExportFormat, rec string, publish bool) (DeckExportJob, error) {
	return l.StartBoardExport(artifact, format, rec, "", publish)
}

// StartBoardExport is StartDeckExport of one board ("" for every board).
func (l *Library) StartBoardExport(artifact string, format DeckExportFormat, rec, board string, publish bool) (DeckExportJob, error) {
	return l.startExport(artifact, format, rec, board, nil, publish, "")
}

// startExport also counts who as one that waits for the job (LeaveDeckExport); "" is nobody.
func (l *Library) startExport(artifact string, format DeckExportFormat, rec, board string, view *BoardView, publish bool, who string) (DeckExportJob, error) {
	exp, ok := DeckExporterOf(format)
	if !ok {
		return DeckExportJob{}, fmt.Errorf("%s: %s", locale.Pick("This format is not built yet", "Этот формат ещё не готов"), format)
	}
	s := l.deckJobs()
	s.mu.Lock()
	s.sweepLocked(l)
	for _, j := range s.jobs {
		if view == nil && j.view == nil && j.artifact == artifact && j.Format == format && j.rec == rec && j.board == board && (j.State == DeckJobQueued || j.State == DeckJobRunning) {
			j.publish = j.publish || publish
			j.awaited(who)
			snap := j.snapshot()
			s.mu.Unlock()
			return snap, nil
		}
	}
	id := randomHex(8)
	j := &deckJob{
		DeckExportJob: DeckExportJob{ID: id, Format: format, Board: board, State: DeckJobQueued, At: time.Now().UTC().Format(time.RFC3339)},
		artifact:      artifact, rec: rec, board: board, view: view, publish: publish, ext: exp.Ext, made: time.Now(),
		waiters: map[string]time.Time{},
	}
	j.awaited(who)
	for _, need := range exp.Needs {
		if err := l.deckBinary(need); err != nil {
			msg := err.Error()
			j.State, j.Error = DeckJobFailed, &msg
			s.jobs[jobKey(artifact, id)] = j
			snap := j.snapshot()
			s.mu.Unlock()
			return snap, nil
		}
	}
	dir := filepath.Join(l.ArtifactDir(artifact), DeckExportsDir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		s.mu.Unlock()
		return DeckExportJob{}, err
	}
	if board != "" && format == DeckExportPNG {
		j.ext = "png"
	}
	j.path = filepath.Join(dir, id+"."+j.ext)
	ctx, stop := context.WithCancelCause(context.Background())
	j.stop = stop
	s.jobs[jobKey(artifact, id)] = j
	snap := j.snapshot()
	s.mu.Unlock()
	go l.runDeckJob(ctx, j, exp, deckTurn())
	return snap, nil
}

// DeckExportJobOf is a job by id; false when the machine does not know it (it restarted, or a day passed).
func (l *Library) DeckExportJobOf(artifact, id string) (DeckExportJob, string, bool) {
	s := l.deckJobs()
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[jobKey(artifact, id)]
	if j == nil {
		return DeckExportJob{}, "", false
	}
	return j.snapshot(), j.path, true
}

// awaited counts who among those who wait for the job; the lock is held.
func (j *deckJob) awaited(who string) {
	if who != "" {
		j.waiters[who] = time.Now()
	}
}

// deckExportHeard notes that a waiter of a job still asks about it.
func (l *Library) deckExportHeard(artifact, id, who string) {
	s := l.deckJobs()
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[jobKey(artifact, id)]; j != nil {
		if _, waits := j.waiters[who]; waits {
			j.awaited(who)
		}
	}
}

// LeaveDeckExport is a waiter that needs a job no more: the job stops, unless somebody else waits for it. It gives the
// job as it is then; false when the machine does not know it.
func (l *Library) LeaveDeckExport(artifact, id, who string) (DeckExportJob, bool) {
	s := l.deckJobs()
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[jobKey(artifact, id)]
	if j == nil {
		return DeckExportJob{}, false
	}
	delete(j.waiters, who)
	for _, heard := range j.waiters {
		if time.Since(heard) < deckWaiterGone {
			return j.snapshot(), true
		}
	}
	j.cancel()
	return j.snapshot(), true
}

// CancelDeckExport stops a job that waits or runs, for everybody who waits for it, and gives the job as it is then: a
// finished one stays as it finished. false when the machine does not know it.
func (l *Library) CancelDeckExport(artifact, id string) (DeckExportJob, bool) {
	s := l.deckJobs()
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[jobKey(artifact, id)]
	if j == nil {
		return DeckExportJob{}, false
	}
	j.cancel()
	return j.snapshot(), true
}

// cancel stops a job that waits or runs; the lock is held.
func (j *deckJob) cancel() {
	if j.State == DeckJobQueued || j.State == DeckJobRunning {
		j.end(errDeckCanceled)
		j.stop(errDeckCanceled)
	}
}

// end marks a job as failed with why; the lock is held. The first end stays.
func (j *deckJob) end(why error) {
	if j.State == DeckJobFailed {
		return
	}
	msg := line(deckFailure(why))
	if errors.Is(why, errDeckCanceled) {
		j.Canceled = true
		msg = locale.Pick("The export was stopped", "Экспорт остановлен")
	}
	j.State, j.Error, j.Slide, j.Slides = DeckJobFailed, &msg, 0, 0
}

func (l *Library) runDeckJob(ctx context.Context, j *deckJob, exp DeckExporter, turn chan struct{}) {
	s := l.deckJobs()
	set := func(fn func()) {
		s.mu.Lock()
		fn()
		s.mu.Unlock()
	}
	defer func() {
		j.stop(nil)
		// The markup of a view is megabytes: it does not stay with the finished job.
		set(func() { j.view = nil })
		time.AfterFunc(deckJobTTL, func() { s.drop(j) })
	}()
	select {
	case <-turn:
	case <-ctx.Done():
		if deckTurnLeave(turn) {
			return
		}
	}
	defer deckTurnDone()
	set(func() {
		if j.State == DeckJobQueued {
			j.State = DeckJobRunning
		}
	})
	if ctx.Err() != nil {
		return
	}
	// What the export reads is the deck as of now: a published PDF carries this time, so a change made while it was
	// built leaves it behind the deck (deckpdfauto.go).
	began := time.Now()
	ctx, cancel := context.WithTimeout(ctx, deckJobTimeout)
	defer cancel()
	tmp := j.path + ".part"
	err := func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("the export broke: %v", r)
			}
		}()
		return exp.Run(ctx, DeckExportRun{
			L: l, Artifact: j.artifact, Rec: j.rec, Board: j.board, View: j.view, Out: tmp,
			Progress: func(p float64) {
				if p < 0 {
					p = 0
				}
				if p > 0.99 {
					p = 0.99
				}
				set(func() {
					if p > j.Progress {
						j.Progress = p
					}
				})
			},
			At: func(slide, of int) {
				if of < 2 {
					slide, of = 0, 0
				}
				set(func() {
					if j.State == DeckJobRunning {
						j.Slide, j.Slides = slide, of
					}
				})
			},
			Note: func(note string) {
				set(func() {
					if !slices.Contains(j.notes, note) {
						j.notes = append(j.notes, note)
					}
					j.Note = line(deckNote(j.lacks, j.notes))
				})
			},
			Lacks: func(title, what string) {
				set(func() {
					j.lacks = addLack(j.lacks, title, what)
					j.Note = line(deckNote(j.lacks, j.notes))
				})
			},
		})
	}()
	if err == nil {
		// What finished at the moment it was stopped is stopped.
		err = context.Cause(ctx)
	}
	if err == nil {
		err = os.Rename(tmp, j.path)
	}
	if err == nil && j.publish && j.Format == DeckExportPDF {
		err = l.publishDeckFile(j.artifact, j.path, "deck.pdf")
		if err == nil {
			pub := filepath.Join(l.ArtifactDir(j.artifact), filepath.FromSlash(DeckPublishedDir), "deck.pdf")
			err = os.Chtimes(pub, began, began)
		}
	}
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = errors.New(locale.Pick("The export took too long and was stopped", "Экспорт шёл слишком долго и был остановлен"))
	}
	set(func() {
		if err == nil && j.State == DeckJobRunning {
			name := filepath.Base(j.path)
			j.State, j.Progress, j.File, j.Slide, j.Slides = DeckJobDone, 1, &name, 0, 0
			return
		}
		_ = os.Remove(tmp)
		_ = os.Remove(j.path)
		if err != nil {
			j.end(err)
		}
	})
}

// publishDeckFile copies a finished export to the folder guests read from, whole or not at all.
func (l *Library) publishDeckFile(artifact, from, name string) error {
	dir := filepath.Join(l.ArtifactDir(artifact), DeckPublishedDir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := filepath.Join(dir, "."+name+"."+randomHex(4)+".tmp")
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// drop forgets a finished job and deletes its file.
func (s *deckJobs) drop(j *deckJob) {
	s.mu.Lock()
	if cur := s.jobs[jobKey(j.artifact, j.ID)]; cur == j && (j.State == DeckJobDone || j.State == DeckJobFailed) {
		delete(s.jobs, jobKey(j.artifact, j.ID))
		if j.path != "" {
			_ = os.Remove(j.path)
		}
	}
	s.mu.Unlock()
}

// sweepLocked forgets the jobs a day old (their timers may have been lost to a restart of the page) and keeps the
// list short.
func (s *deckJobs) sweepLocked(l *Library) {
	for k, j := range s.jobs {
		if time.Since(j.made) > deckJobTTL && (j.State == DeckJobDone || j.State == DeckJobFailed) {
			delete(s.jobs, k)
			if j.path != "" {
				_ = os.Remove(j.path)
			}
		}
	}
	for len(s.jobs) > deckJobKeep {
		var oldest string
		var at time.Time
		for k, j := range s.jobs {
			if (j.State == DeckJobDone || j.State == DeckJobFailed) && (oldest == "" || j.made.Before(at)) {
				oldest, at = k, j.made
			}
		}
		if oldest == "" {
			return
		}
		if j := s.jobs[oldest]; j.path != "" {
			_ = os.Remove(j.path)
		}
		delete(s.jobs, oldest)
	}
}

// SweepDeckExports deletes the files of a project's exports a day old: what a restart left behind.
func (l *Library) SweepDeckExports(artifact string) {
	dir := filepath.Join(l.ArtifactDir(artifact), DeckExportsDir)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > deckJobTTL {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// deckJobValue is a job as the routes answer it.
func deckJobValue(j DeckExportJob) *jsvalue.Object {
	o := jsvalue.NewObject("id", j.ID, "format", string(j.Format), "state", string(j.State), "progress", j.Progress,
		"file", strOrNull(j.File), "error", strOrNull(j.Error), "at", j.At)
	if j.Slides > 0 {
		o.Set("slide", j.Slide)
		o.Set("slides", j.Slides)
	}
	if j.Canceled {
		o.Set("canceled", true)
	}
	if j.Note != "" {
		o.Set("note", j.Note)
	}
	return o
}

func strOrNull(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// exportWaiter is who waits for an export of a page: the person, whatever page of theirs asks.
func (a *API) exportWaiter(r *http.Request) string {
	who, _ := a.L.IdentityOf(a.PersonOf(r))
	return "person " + who.PersonID
}

// DeckExport is POST {artifact, format, rec?, publish?} (view; publish needs edit): the new DeckExportJob; POST
// {artifact, job, cancel: true} (view): the job, stopped unless somebody else waits for it; and GET ?artifact=&job= (view): the job.
func (a *API) DeckExport(r *http.Request) Answer {
	body, refused := a.guardLimit(r, boardViewBodyMax, http.MethodGet, http.MethodPost)
	if refused != nil {
		return *refused
	}
	h := noStore()
	bad := func(status int, msg string) Answer { return JSON(r, status, errorBody(msg), h) }
	artifact := QueryString(r, "artifact")
	if r.Method != http.MethodGet {
		artifact = ""
		if v, ok := Field(body, "artifact").(string); ok {
			artifact = v
		}
	}
	if !IsLibraryID(artifact) {
		return bad(http.StatusBadRequest, locale.Pick("Unknown design", "Неизвестный макет"))
	}
	if no := a.gate(r, artifact, RoleView); no != nil {
		return *no
	}
	if r.Method == http.MethodGet {
		a.L.deckExportHeard(artifact, QueryString(r, "job"), a.exportWaiter(r))
		j, _, ok := a.L.DeckExportJobOf(artifact, QueryString(r, "job"))
		if !ok {
			return bad(http.StatusNotFound, locale.Pick("No such export: it may be older than a day", "Такого экспорта нет: возможно, он старше суток"))
		}
		return JSON(r, http.StatusOK, deckJobValue(j), h)
	}
	if Field(body, "cancel") == true {
		id, _ := Field(body, "job").(string)
		j, ok := a.L.LeaveDeckExport(artifact, id, a.exportWaiter(r))
		if !ok {
			return bad(http.StatusNotFound, locale.Pick("No such export: it may be older than a day", "Такого экспорта нет: возможно, он старше суток"))
		}
		return JSON(r, http.StatusOK, deckJobValue(j), h)
	}
	format := DeckExportFormat(jscompat.String(Field(body, "format")))
	known := false
	for _, f := range DeckExportFormats {
		known = known || f == format
	}
	if !known {
		return bad(http.StatusBadRequest, locale.Pick("Unknown format", "Неизвестный формат"))
	}
	rec := ""
	if v, ok := Field(body, "rec").(string); ok {
		rec = v
	}
	if rec != "" && !deckIDRe.MatchString(rec) {
		return bad(http.StatusBadRequest, locale.Pick("Unknown recording", "Неизвестная запись"))
	}
	board := ""
	if v, ok := Field(body, "board").(string); ok && v != "" {
		if !DeckExportOfBoard[format] || !a.L.hasBoard(artifact, v) {
			return bad(http.StatusBadRequest, locale.Pick("Unknown board", "Неизвестная доска"))
		}
		board = v
	}
	// An archive hands over the project's files, not what it shows: for those who may change it.
	if format == DeckExportZip || format == DeckExportBundle {
		if no := a.gate(r, artifact, RoleEdit); no != nil {
			return *no
		}
	}
	publish := Field(body, "publish") == true
	if publish {
		if format != DeckExportPDF {
			return bad(http.StatusBadRequest, locale.Pick("Only the PDF is published here", "Здесь публикуется только PDF"))
		}
		if no := a.gate(r, artifact, RoleEdit); no != nil {
			return *no
		}
	}
	a.L.SweepDeckExports(artifact)
	var view *BoardView
	if board != "" && !publish && (format == DeckExportPNG || format == DeckExportPDF) {
		// The markup is opened in the machine's browser: it is taken only from those who may write the board itself.
		view = readBoardView(Field(body, "view"), a.gate(r, artifact, RoleEdit) == nil)
	}
	j, err := a.L.startExport(artifact, format, rec, board, view, publish, a.exportWaiter(r))
	if err != nil {
		status := http.StatusInternalServerError
		if _, ok := DeckExporterOf(format); !ok {
			status = http.StatusNotImplemented
		}
		return bad(status, err.Error())
	}
	return JSON(r, http.StatusAccepted, deckJobValue(j), h)
}

// deckTypes are the media types of the files an export makes.
var deckTypes = map[string]string{
	"pdf":  "application/pdf",
	"png":  "image/png",
	"zip":  "application/zip",
	"pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	"html": "text/html; charset=utf-8",
	"mp4":  "video/mp4",
}

// deckIDRe is the id of a recording (a ULID).
var deckIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// rfc5987 escapes a file name for the filename* parameter.
func rfc5987(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_', c == '~':
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

var deckNameBad = regexp.MustCompile(`[\\/:*?"<>|\x00-\x1f]+`)

// deckFileName is the name a download is given: the deck's title and the format's extension.
func deckFileName(title, ext string) string {
	name := strings.TrimSpace(deckNameBad.ReplaceAllString(title, " "))
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > 80 {
		name = strings.TrimSpace(string(r[:80]))
	}
	name = strings.TrimLeft(name, ".")
	if name == "" {
		name = "deck"
	}
	return name + "." + ext
}

// asciiFileName is the same name for a client that reads only the plain filename parameter.
func asciiFileName(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r < unicode.MaxASCII && unicode.IsPrint(r) && r != '"' && r != '%' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// ExportDownload is a finished export as it is handed over: its file, its name after the deck's title, its type and
// the Content-Disposition of the download. The hub's render worker hands an export over the same way.
type ExportDownload struct {
	Path, Name, Type, Disposition string
}

// DeckExportDownload is the download of a finished job; false when there is none.
func (l *Library) DeckExportDownload(artifact, id string) (ExportDownload, bool) {
	j, path, ok := l.DeckExportJobOf(artifact, id)
	if !ok || j.State != DeckJobDone || path == "" {
		return ExportDownload{}, false
	}
	ext := strings.TrimPrefix(filepath.Ext(path), ".")
	if j.Format == DeckExportPNG && j.Board == "" {
		ext = "zip"
	}
	title := ""
	if art := l.ReadArtifact(artifact); art != nil {
		title = art.Title
		for _, b := range art.Boards {
			if j.Board != "" && (b.ID == j.Board || b.Path == j.Board) && b.Title != "" {
				title += " — " + b.Title
			}
		}
	}
	if j.Format == DeckExportBundle {
		title += " " + locale.Pick("(all)", "(всё)")
	}
	name := deckFileName(title, ext)
	ctype := deckTypes[ext]
	if ctype == "" {
		ctype = mime.TypeByExtension("." + ext)
	}
	return ExportDownload{Path: path, Name: name, Type: ctype,
		Disposition: `attachment; filename="` + asciiFileName(name) + `"; filename*=UTF-8''` + rfc5987(name)}, true
}

// DeckExportFile is GET ?artifact=&job= (view): the finished file as an attachment named after the deck's title.
func (a *API) DeckExportFile(w http.ResponseWriter, r *http.Request) {
	if !a.imageGuard(w, r) {
		return
	}
	artifact := QueryString(r, "artifact")
	if !IsLibraryID(artifact) {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if a.denyImage(w, r, artifact) {
		return
	}
	d, ok := a.L.DeckExportDownload(artifact, QueryString(r, "job"))
	if !ok {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	f, err := os.Open(d.Path)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Type", d.Type)
	h.Set("Cache-Control", "private, no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", d.Disposition)
	name := d.Name
	http.ServeContent(w, r, name, st.ModTime(), f)
}
