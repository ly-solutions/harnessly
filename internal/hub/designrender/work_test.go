package designrender

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

func workSetup(t *testing.T) (*Service, *fakeRoom, http.Handler) {
	t.Helper()
	s, room, _ := setup(t)
	s.UseBundles(func(_ context.Context, spaceID, project string, rev int64, w io.Writer) error {
		_, err := io.WriteString(w, spaceID+"/"+project+"@"+string(rune('0'+rev)))
		return err
	})
	mux := http.NewServeMux()
	mux.Handle("POST "+ClaimPath, httpx.Handler(s.ServeClaim))
	mux.Handle("POST "+DonePath, httpx.Handler(s.ServeDone))
	mux.Handle("POST "+ProgressPath, httpx.Handler(s.ServeProgress))
	mux.Handle("GET "+BundlePath, httpx.Handler(s.ServeBundle))
	return s, room, mux
}

func workJob(kind, args string) Job {
	return Job{SpaceID: "sp", MachineID: "m1", OwnerID: "u1", Prefix: "/api/x", Project: "p1", Board: args, Kind: kind, Rev: 3}
}

func claimed(t *testing.T, h http.Handler, query string) Job {
	t.Helper()
	rec := call(h, ClaimPath+query, nil, token)
	if rec.Code != http.StatusOK {
		t.Fatalf("claim: %d %s", rec.Code, rec.Body)
	}
	var j Job
	if err := json.Unmarshal(rec.Body.Bytes(), &j); err != nil {
		t.Fatal(err)
	}
	return j
}

func TestCheckRunsOnTheProjectsCopy(t *testing.T) {
	s, room, h := workSetup(t)
	ctx := context.Background()
	if _, err := New(nil, nil, nil, token, nil, nil).Run(ctx, workJob(KindCheck, "*")); err == nil {
		t.Fatal("a hub without copies of projects queued a check")
	}
	wk, err := s.Run(ctx, workJob(KindCheck, "*"))
	if err != nil || wk.State != "queued" || wk.ID == "" {
		t.Fatalf("run: %+v %v", wk, err)
	}
	if again, _ := s.Run(ctx, workJob(KindCheck, "*")); again.ID != wk.ID {
		t.Fatal("the same check at the same revision was queued twice")
	}
	// A worker busy with a check or an export takes pictures only.
	short, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	if j, err := s.claim(short, true); err != nil || j != nil {
		t.Fatalf("pictures only gave a check: %+v %v", j, err)
	}
	j := claimed(t, h, "")
	if j.Kind != KindCheck || j.Board != "*" || j.Path != "" || j.Project != "p1" {
		t.Fatalf("job: %+v", j)
	}
	// The copy is the worker's only: by its token, of a claimed job.
	req := httptest.NewRequest(http.MethodGet, BundlePath+"?id="+j.ID, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("a copy without the token: %d", rec.Code)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "sp/p1@3" {
		t.Fatalf("copy: %d %q", rec.Code, rec.Body)
	}
	if rec := call(h, DonePath+"?id="+j.ID, []byte("not an archive"), token); rec.Code != http.StatusBadRequest {
		t.Fatalf("a check's result that is not gzip: %d", rec.Code)
	}
	result := append([]byte{0x1f, 0x8b}, bytes.Repeat([]byte{7}, 50)...)
	if rec := call(h, DonePath+"?id="+j.ID, result, token); rec.Code != http.StatusNoContent {
		t.Fatalf("done: %d %s", rec.Code, rec.Body)
	}
	last, ok, err := s.Last(ctx, "sp", "p1", KindCheck)
	if err != nil || !ok || last.State != "done" || last.Result == "" {
		t.Fatalf("last: %+v %v %v", last, ok, err)
	}
	rc, err := s.OpenResult(ctx, "sp", last.Result)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, result) || len(room.blobs) != 1 {
		t.Fatalf("stored result: %d bytes, %d blobs", len(got), len(room.blobs))
	}
	// A claimed job is no longer given its copy once done.
	req = httptest.NewRequest(http.MethodGet, BundlePath+"?id="+j.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("a copy of a done job: %d", rec.Code)
	}
}

func TestExportKeepsItsDispositionAndFailedRunsAgain(t *testing.T) {
	s, _, h := workSetup(t)
	ctx := context.Background()
	wk, err := s.Run(ctx, workJob(KindExport, "pdf\n\n"))
	if err != nil {
		t.Fatal(err)
	}
	j := claimed(t, h, "")
	if j.ID != wk.ID || j.Kind != KindExport {
		t.Fatalf("job: %+v", j)
	}
	if rec := call(h, DonePath+"?id="+j.ID+"&error=no+chrome", nil, token); rec.Code != http.StatusNoContent {
		t.Fatalf("error: %d %s", rec.Code, rec.Body)
	}
	failed, ok, _ := s.WorkOf(ctx, "sp", "p1", KindExport, wk.ID)
	if !ok || failed.State != "failed" || failed.Error != "no chrome" {
		t.Fatalf("a work job that failed is not left failed at once: %+v", failed)
	}
	again, err := s.Run(ctx, workJob(KindExport, "pdf\n\n"))
	if err != nil || again.ID != wk.ID || again.State != "queued" || again.Error != "" {
		t.Fatalf("a failed export asked again: %+v %v", again, err)
	}
	j = claimed(t, h, "")
	req := httptest.NewRequest(http.MethodPost, DonePath+"?id="+j.ID, bytes.NewReader([]byte("%PDF-1.7 …")))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Render-Disposition", `attachment; filename="deck.pdf"`)
	req.Header.Set("X-Render-Note", base64.StdEncoding.EncodeToString([]byte("«Цены» без шрифта\n\x00Inter")))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("done: %d %s", rec.Code, rec.Body)
	}
	done, ok, _ := s.WorkOf(ctx, "sp", "p1", KindExport, wk.ID)
	if !ok || done.State != "done" || done.Disposition != `attachment; filename="deck.pdf"` || done.Board != "pdf\n\n" ||
		done.Note != "«Цены» без шрифта Inter" {
		t.Fatalf("done: %+v", done)
	}
	if _, ok, _ := s.WorkOf(ctx, "other", "p1", KindExport, wk.ID); ok {
		t.Fatal("another space sees the export")
	}
}

func TestExportSaysItsSlideAndIsStopped(t *testing.T) {
	s, _, h := workSetup(t)
	ctx := context.Background()
	ask := workJob(KindExport, "pdf\n\n")
	wk, err := s.Run(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	at := func(id string) string { return ProgressPath + "?id=" + id + "&slide=4&slides=35" }
	if rec := call(h, at(wk.ID), nil, token); rec.Code != http.StatusConflict {
		t.Fatalf("progress of a job nobody took: %d", rec.Code)
	}
	j := claimed(t, h, "")
	if rec := call(h, at(j.ID), nil, "wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("progress without the token: %d", rec.Code)
	}
	if rec := call(h, at(j.ID), nil, token); rec.Code != http.StatusNoContent {
		t.Fatalf("progress: %d %s", rec.Code, rec.Body)
	}
	if got, _, _ := s.WorkOf(ctx, "sp", "p1", KindExport, j.ID); got.Slide != 4 || got.Slides != 35 {
		t.Fatalf("at: %+v", got)
	}
	if _, ok, _ := s.Cancel(ctx, "other", "p1", KindExport, j.ID, "u1"); ok {
		t.Fatal("another space stopped the export")
	}
	stopped, ok, err := s.Cancel(ctx, "sp", "p1", KindExport, j.ID, "u1")
	if err != nil || !ok || stopped.State != "failed" || !stopped.Canceled {
		t.Fatalf("cancel: %+v %v %v", stopped, ok, err)
	}
	// Asked again it is a new job: the first one's worker is told to stop, and what it still sends is refused.
	again, err := s.Run(ctx, ask)
	if err != nil || again.ID == wk.ID || again.State != "queued" || again.Canceled || again.Slides != 0 {
		t.Fatalf("again: %+v %v", again, err)
	}
	if j := claimed(t, h, ""); j.ID != again.ID {
		t.Fatalf("claimed %+v", j)
	}
	if rec := call(h, at(wk.ID), nil, token); rec.Code != http.StatusConflict {
		t.Fatalf("progress of a stopped job: %d", rec.Code)
	}
	if rec := call(h, DonePath+"?id="+wk.ID, []byte("%PDF-1.7 late"), token); rec.Code != http.StatusNotFound {
		t.Fatalf("a late result: %d", rec.Code)
	}
	if rec := call(h, DonePath+"?id="+again.ID, []byte("%PDF-1.7"), token); rec.Code != http.StatusNoContent {
		t.Fatalf("done: %d %s", rec.Code, rec.Body)
	}
	// One that is done stays done, and is not stopped any more.
	if done, _, _ := s.Cancel(ctx, "sp", "p1", KindExport, again.ID, "u1"); done.State != "done" || done.Canceled || done.Slides != 0 {
		t.Fatalf("cancel of a done export: %+v", done)
	}
}

// Two people who ask for the same export wait for one job: it is stopped when neither needs it.
func TestExportIsStoppedByTheLastWhoWaitsForIt(t *testing.T) {
	s, _, _ := workSetup(t)
	ctx := context.Background()
	now := time.UnixMilli(1_764_000_000_000)
	s.now = func() time.Time { return now }
	ask := func(who string) Work {
		t.Helper()
		j := workJob(KindExport, "pptx\n\n")
		j.Who = who
		wk, err := s.Run(ctx, j)
		if err != nil {
			t.Fatal(err)
		}
		return wk
	}
	leave := func(id, who string) Work {
		t.Helper()
		wk, ok, err := s.Cancel(ctx, "sp", "p1", KindExport, id, who)
		if err != nil || !ok {
			t.Fatalf("cancel: %v %v", ok, err)
		}
		return wk
	}
	first := ask("ann")
	if second := ask("bob"); second.ID != first.ID {
		t.Fatalf("two jobs: %s, %s", first.ID, second.ID)
	}
	if wk := leave(first.ID, "bob"); wk.Canceled || wk.State != "queued" {
		t.Fatalf("bob stopped it for ann: %+v", wk)
	}
	if wk := leave(first.ID, "ann"); !wk.Canceled || wk.State != "failed" {
		t.Fatalf("nobody waits: %+v", wk)
	}
	// Whoever is silent for long is gone, whoever asks about the export is there.
	next := ask("ann")
	if next.ID == first.ID || next.State != "queued" {
		t.Fatalf("a new one: %+v", next)
	}
	now = now.Add(waiterGone - time.Second)
	if _, ok, err := s.Follow(ctx, "sp", "p1", KindExport, next.ID, "ann"); !ok || err != nil {
		t.Fatalf("follow: %v %v", ok, err)
	}
	ask("bob")
	now = now.Add(waiterHeard)
	if wk := leave(next.ID, "bob"); wk.Canceled {
		t.Fatalf("stopped under ann: %+v", wk)
	}
	if _, _, err := s.Follow(ctx, "sp", "p1", KindExport, next.ID, "bob"); err != nil {
		t.Fatal(err)
	}
	ask("bob")
	now = now.Add(waiterGone - time.Second)
	if wk := leave(next.ID, "bob"); !wk.Canceled {
		t.Fatalf("it runs for one who is gone: %+v", wk)
	}
}

func TestNoteOfAnExportIsPlainText(t *testing.T) {
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for in, want := range map[string]string{
		"":                             "",
		"not base64!":                  "",
		b64("«Цены» без шрифта"):       "«Цены» без шрифта",
		b64("a\x00b\r\nc"):             "a b c",
		b64("ok\xff"):                  "ok",
		b64(strings.Repeat("я", 2000)): strings.Repeat("я", 1000),
	} {
		if got := noteOf(in); got != want {
			t.Errorf("noteOf(%q) = %q, want %q", in, got, want)
		}
	}
}
