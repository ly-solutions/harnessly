package dot

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
)

func utcAt(y int, mo time.Month, d, h, mi int) int64 {
	return time.Date(y, mo, d, h, mi, 0, 0, time.UTC).UnixMilli()
}

func httpCode(err error) string {
	var he *httpx.Error
	if errors.As(err, &he) {
		return he.Code
	}
	return ""
}

func addMark(t *testing.T, s *Service, caseID string, m CaseMark) CaseMark {
	t.Helper()
	got, _, err := s.UpsertMark(context.Background(), "u1", caseID, m, "тест", "")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// The «transfer» family: a meeting 14:00–16:00 UTC and a departure at 18:00 UTC leave 120 minutes, not «4 hours»;
// under the 240-minute minimum it is tight, counted by the hub, not by the model.
func TestTimeMarginTransferIsTight(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	meeting := newCase(t, s, "Встреча с партнёром")
	trip := newCase(t, s, "Поездка в Мадрид")
	addMark(t, s, meeting.ID, CaseMark{Kind: MarkEvent, Label: "Встреча", At: utcAt(2026, 12, 20, 14, 0), EndAt: utcAt(2026, 12, 20, 16, 0)})

	cs, err := s.ComputeMarkCollisions(ctx, "u1", trip.ID, utcAt(2026, 12, 20, 18, 0), 0, 240)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || cs[0].MarginMin != 120 || cs[0].Overlap || cs[0].Severity != CollisionTight || cs[0].OtherCaseID != meeting.ID {
		t.Fatalf("want one tight collision of 120 min with the meeting, got %+v", cs)
	}
	if cs[0].Local == "" {
		t.Fatal("the other plan's local time must be given")
	}
}

// 239 minutes of room is tight at a 240 minimum, 241 is not; the probe's own case never collides with itself.
func TestTimeMarginThresholdEdges(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	exam := newCase(t, s, "Экзамен по матану")
	trip := newCase(t, s, "Рейс домой")
	addMark(t, s, exam.ID, CaseMark{Kind: MarkEvent, Label: "Экзамен", At: utcAt(2027, 1, 15, 7, 0), EndAt: utcAt(2027, 1, 15, 9, 0)})

	for _, tc := range []struct {
		start int64
		want  int
	}{{utcAt(2027, 1, 15, 12, 59), 1}, {utcAt(2027, 1, 15, 13, 1), 0}} {
		cs, err := s.ComputeMarkCollisions(ctx, "u1", trip.ID, tc.start, 0, 240)
		if err != nil {
			t.Fatal(err)
		}
		if len(cs) != tc.want {
			t.Fatalf("start %s: want %d collisions, got %+v", time.UnixMilli(tc.start).UTC(), tc.want, cs)
		}
		if tc.want == 1 && cs[0].MarginMin != 239 {
			t.Fatalf("want 239 min, got %d", cs[0].MarginMin)
		}
	}
	if cs, _ := s.ComputeMarkCollisions(ctx, "u1", exam.ID, utcAt(2027, 1, 15, 8, 0), 0, 240); len(cs) != 0 {
		t.Fatalf("a case never collides with itself: %+v", cs)
	}
}

// An overlap is found whatever zone the times were written in: an exam 10:00–12:00 in Moscow and a flight at 15:30 in
// Bali (UTC+8) are the same moment 07:30 UTC.
func TestTimeMarginOverlapAcrossZones(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	exam := newCase(t, s, "Сессия")
	trip := newCase(t, s, "Лиссабон")
	addMark(t, s, exam.ID, CaseMark{Kind: MarkEvent, Label: "Экзамен", At: mskAt(2027, 1, 15, 10, 0).UnixMilli(), EndAt: mskAt(2027, 1, 15, 12, 0).UnixMilli()})
	bali := time.FixedZone("WITA", 8*3600)
	flight := time.Date(2027, 1, 15, 15, 30, 0, 0, bali).UnixMilli()
	cs, err := s.ComputeMarkCollisions(ctx, "u1", trip.ID, flight, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 || !cs[0].Overlap || cs[0].MarginMin != 0 || cs[0].Severity != CollisionOverlap {
		t.Fatalf("want an overlap, got %+v", cs)
	}
	// A span over a span: minus how long they overlap.
	cs, _ = s.ComputeMarkCollisions(ctx, "u1", trip.ID, mskAt(2027, 1, 15, 11, 0).UnixMilli(), mskAt(2027, 1, 15, 13, 0).UnixMilli(), 0)
	if len(cs) != 1 || cs[0].MarginMin != -60 {
		t.Fatalf("want -60 min of overlap, got %+v", cs)
	}
	// A fuzzy window: inside it, not an overlap of two fixed plans.
	addMark(t, s, exam.ID, CaseMark{Kind: MarkWindow, Label: "Зимняя сессия", At: mskAt(2027, 1, 12, 0, 0).UnixMilli(), EndAt: mskAt(2027, 1, 30, 23, 59).UnixMilli(), Precision: PrecDay})
	cs, _ = s.ComputeMarkCollisions(ctx, "u1", trip.ID, mskAt(2027, 1, 20, 9, 0).UnixMilli(), 0, 0)
	if len(cs) != 1 || cs[0].Severity != CollisionInsideWindow {
		t.Fatalf("want inside_window, got %+v", cs)
	}
}

func TestContextGraphSourcesEdgesAndContext(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	study := newCase(t, s, "Учёба: Курс CS-24, 3 курс")
	if err := s.SetCaseLifecycle(ctx, "u1", study.ID, LifecycleOngoing, "сфера", "person"); err != nil {
		t.Fatal(err)
	}
	session, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Зимняя сессия", ParentID: study.ID})
	if err != nil {
		t.Fatal(err)
	}

	channel, err := s.UpsertSource(ctx, "u1", SourceInput{Kind: "channel", Locator: "tg:-1001", Title: "Курс CS-24 — канал программы", WhatLivesHere: "расписание, дедлайны, правила посещения"})
	if err != nil {
		t.Fatal(err)
	}
	again, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "channel", Locator: "tg:-1001"})
	if again.ID != channel.ID || again.Title != channel.Title || again.Origin != SourceOriginLearned {
		t.Fatalf("an upsert keeps the place and its title: %+v", again)
	}
	mail, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "mail_label", Locator: "gmail:label/lms", Title: "Почта LMS", Origin: SourceOriginUser})
	yes := true
	private, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "chat", Locator: "tg:42", Title: "Психотерапевт", Sensitive: &yes})

	if _, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeSphere, FromID: study.ID, Rel: RelAboutSource, ToKind: NodeSource, ToID: channel.ID, EvidenceRef: "ev1"}); err != nil {
		t.Fatal(err)
	}
	e, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeSphere, FromID: study.ID, Rel: RelAboutSource, ToKind: NodeSource, ToID: channel.ID, EvidenceRef: "ev2"})
	if err != nil || e.Hits != 2 || e.Weight != 2 {
		t.Fatalf("a repeat strengthens the one open link: %+v %v", e, err)
	}
	mailEdge, _ := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeCase, FromID: session.ID, Rel: RelAboutSource, ToKind: NodeSource, ToID: mail.ID})
	if _, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeCase, FromID: study.ID, Rel: "related", ToKind: NodeSource, ToID: mail.ID}); httpCode(err) != "invalid" && err == nil {
		t.Fatal("an unknown relation must be refused")
	}
	if _, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeSource, FromID: channel.ID, Rel: RelInvolvesPerson, ToKind: NodePerson, ToID: "tg:7"}); err == nil {
		t.Fatal("a person is never linked to a place")
	}
	if _, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeCase, FromID: session.ID, Rel: RelKeyOfCase, ToKind: NodeKey, ToID: "HRN-1"}); err != nil {
		t.Fatal("key_of_case is a valid relation:", err)
	}

	// The case sees its own place and its sphere's; the person's own place first.
	nc, err := s.InspectNodeContext(ctx, "u1", NodeCase, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(nc.WhereToLook) != 2 || nc.WhereToLook[0].ID != mail.ID || nc.WhereToLook[1].ID != channel.ID {
		t.Fatalf("whereToLook: %+v", nc.WhereToLook)
	}
	if len(nc.Spheres) != 1 || nc.Spheres[0] != study.Title {
		t.Fatalf("spheres: %v", nc.Spheres)
	}

	// The filter's projection: no sensitive place; the channel carries its sphere.
	fs, err := s.ListSourcesForFilter(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	var sawChannel bool
	for _, f := range fs {
		if f.ID == private.ID {
			t.Fatal("a sensitive place must not reach the filter")
		}
		if f.ID == channel.ID {
			sawChannel = len(f.Spheres) == 1 && f.Spheres[0] == study.Title
		}
	}
	if !sawChannel {
		t.Fatalf("the channel with its sphere: %+v", fs)
	}

	// Closing a link drops it at once, whatever its weight.
	if err := s.CloseEdge(ctx, "u1", mailEdge.ID, "не про сессию"); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseEdge(ctx, "u1", mailEdge.ID, "ещё раз"); httpCode(err) != "edge_not_found" {
		t.Fatalf("a closed link cannot be closed again: %v", err)
	}
	nc, _ = s.InspectNodeContext(ctx, "u1", NodeCase, session.ID)
	if len(nc.WhereToLook) != 1 || nc.WhereToLook[0].ID != channel.ID {
		t.Fatalf("after close: %+v", nc.WhereToLook)
	}
	if _, err := s.InspectNodeContext(ctx, "u2", NodeCase, session.ID); err == nil {
		t.Fatal("another person never opens the case")
	}
}

// A read is counted once: the same evidence for the same place never pumps the prior again; tail risk is kept apart
// and misses do not lower it.
func TestContextGraphOutcomeIsCountedOnce(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	c := newCase(t, s, "Оценка курсов")
	src, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "channel", Locator: "tg:-1002", Title: "Деканат"})
	ev, err := s.RecordRunEvidence(ctx, RunEvidence{RunID: "run1", UserID: "u1", SourceKind: "channel", Summary: "Оценка курсов обязателен"})
	if err != nil {
		t.Fatal(err)
	}
	o := SourceOutcome{SourceID: src.ID, CaseID: c.ID, RunID: "run1", EvidenceRef: ev.ID, Hit: true, Cited: true, Critical: true}
	if n, err := s.RecordSourceOutcome(ctx, "u1", o); err != nil || !n {
		t.Fatalf("first: %v %v", n, err)
	}
	if n, _ := s.RecordSourceOutcome(ctx, "u1", o); n {
		t.Fatal("the same evidence must not be counted twice")
	}
	ext := SourceOutcome{SourceID: src.ID, EvidenceRef: "bus:msg-9", Hit: false}
	if n, _ := s.RecordSourceOutcome(ctx, "u1", ext); !n {
		t.Fatal("an unregistered read is counted once")
	}
	if n, _ := s.RecordSourceOutcome(ctx, "u1", ext); n {
		t.Fatal("an unregistered read is not counted twice")
	}
	got, _ := s.GetSource(ctx, "u1", src.ID)
	if got.Alpha != 2 || got.Beta != 1.3 || got.Hits != 1 || got.TailRisk < 0.49 {
		t.Fatalf("prior after one cited hit and one miss: %+v", got)
	}
	nc, _ := s.InspectNodeContext(ctx, "u1", NodeCase, c.ID)
	if len(nc.WhereToLook) != 1 || nc.WhereToLook[0].ID != src.ID {
		t.Fatalf("a hit links the case to the place: %+v", nc.WhereToLook)
	}
	if _, err := s.RecordSourceOutcome(ctx, "u1", SourceOutcome{SourceID: src.ID}); err == nil {
		t.Fatal("an outcome without evidence is refused")
	}
	// Half a year later the prior is back near neutral, the tail risk only halved.
	*now = now.Add(365 * 24 * time.Hour)
	got, _ = s.GetSource(ctx, "u1", src.ID)
	if got.Use > 0.56 || got.TailRisk < 0.2 {
		t.Fatalf("decay: use %.2f tail %.2f", got.Use, got.TailRisk)
	}
}

func TestContextGraphRecallHub(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	trip := newCase(t, s, "Поездка в Лиссабон")
	addMark(t, s, trip.ID, CaseMark{Kind: MarkEvent, Label: "Рейс в Мадрид", At: utcAt(2027, 1, 15, 11, 30), Stakes: "high"})
	exam := newCase(t, s, "Экзамены зимней сессии")
	if _, err := s.AddCaseFact(ctx, "u1", exam.ID, CaseFact{Kind: "fact", Subject: "экзамен", Text: "Экзамен по матану поставили на 15 января", SourceKind: "agent", Confidence: 0.8, CreatedBy: "agent"}, ""); err != nil {
		t.Fatal(err)
	}
	res, err := s.RecallHub(ctx, "u1", "экз рейс", "")
	if err != nil {
		t.Fatal(err)
	}
	var mark, fact bool
	for _, h := range res.Items {
		mark = mark || (h.Kind == NodeMark && h.Local != "")
		fact = fact || h.Kind == NodeFact
	}
	if !mark || !fact {
		t.Fatalf("«экз рейс» finds the flight with its local time and the exam fact: %+v", res.Items)
	}
	empty, _ := s.RecallHub(ctx, "u1", "квантовая хромодинамика", "")
	if len(empty.Items) != 0 || !empty.Exhausted || empty.Hint == "" {
		t.Fatalf("an empty recall says so and what to do: %+v", empty)
	}
}

func TestFederatedSearchNeedsStopAndSameAs(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	study := newCase(t, s, "Учёба")
	channel, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "channel", Locator: "tg:-1001", Title: "Курс CS-24"})
	drive, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "folder", Locator: "gdrive:abc", Title: "Диск"})
	other, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "chat", Locator: "tg:5", Title: "Друзья"})
	if _, err := s.LinkEdge(ctx, "u1", Edge{FromKind: NodeCase, FromID: study.ID, Rel: RelAboutSource, ToKind: NodeSource, ToID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	var asked []string
	s.SetSourceSearcher(func(_ context.Context, _ string, src Source, q string, _, _ int64) ([]SearchHit, error) {
		asked = append(asked, src.ID)
		if src.ID == channel.ID && strings.Contains(q, "экзамен") {
			return []SearchHit{{Ref: "tg:-1001/77", Title: "Экзамен по матану 15.01 в 10:00", Link: "https://t.me/c/1001/77"}}, nil
		}
		return nil, nil
	})
	req := SearchRequest{Query: "экзамен матан", About: "case:" + study.ID, Need: []string{"дата экзамена"}, Scope: ScopeAuto, RunID: "run-s"}
	res, err := s.FederatedSearch(ctx, "u1", req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Stop || len(res.Missing) != 0 || res.Satisfied["дата экзамена"].Ref != "tg:-1001/77" {
		t.Fatalf("the need is filled from the known place: %+v", res)
	}
	if len(asked) != 1 || asked[0] != channel.ID {
		t.Fatalf("auto asks the known place and stops there, asked %v", asked)
	}
	if res.ExpectedNew != 2 {
		t.Fatalf("expectedNew counts the places a wider search would reach: %d", res.ExpectedNew)
	}
	if res.Satisfied["дата экзамена"].Evidence == "" {
		t.Fatal("a find carries its evidence id for note and report")
	}
	got, _ := s.GetSource(ctx, "u1", channel.ID)
	if got.Hits != 1 {
		t.Fatalf("the read taught the place: %+v", got)
	}

	// The same search again is answered from memory and asks nobody.
	asked = nil
	req.SearchedHashes = []string{res.SearchedID}
	again, _ := s.FederatedSearch(ctx, "u1", req)
	if again.CachedSameAs != res.SearchedID || !again.Stop || len(asked) != 0 {
		t.Fatalf("same search: %+v asked %v", again, asked)
	}
	// The same words in another order are the same search.
	if searchedID("u1", "матан экзамен", req.About, req.Scope, req.Need) != res.SearchedID {
		t.Fatal("word order must not make a new search")
	}

	// Nothing known has it: auto widens once, then says there is nowhere left.
	asked = nil
	none, _ := s.FederatedSearch(ctx, "u1", SearchRequest{Query: "пересдача", About: "case:" + study.ID, Need: []string{"дата пересдачи"}})
	if len(asked) != 3 || !none.Stop || none.ExpectedNew != 0 || !none.Exhausted || len(none.Missing) != 1 {
		t.Fatalf("auto widens to all, then stops: asked %v, %+v", asked, none)
	}
	_ = drive
	_ = other

	// Scope known never widens.
	asked = nil
	known, _ := s.FederatedSearch(ctx, "u1", SearchRequest{Query: "пересдача", About: "case:" + study.ID, Need: []string{"дата пересдачи"}, Scope: ScopeKnown})
	if len(asked) != 1 || known.Stop || known.ExpectedNew != 2 || !strings.Contains(known.Hint, "scope=wide") {
		t.Fatalf("known: asked %v, %+v", asked, known)
	}
}

func TestNoteWithEvidenceReturnsCollisions(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	trip := newCase(t, s, "Поездка")
	addMark(t, s, trip.ID, CaseMark{Kind: MarkEvent, Label: "Рейс", At: utcAt(2027, 1, 15, 11, 30)})
	exam := newCase(t, s, "Экзамен")

	_, err := s.NoteWithEvidence(ctx, "u1", NoteRequest{On: "case:" + exam.ID, Kind: "mark", Label: "Экзамен", At: utcAt(2027, 1, 15, 7, 0), EndAt: utcAt(2027, 1, 15, 9, 0)})
	if httpCode(err) != "evidence_unknown" {
		t.Fatalf("a note without evidence is refused: %v", err)
	}
	if _, err := s.NoteWithEvidence(ctx, "u1", NoteRequest{On: "case:" + exam.ID, Kind: "fact", Text: "x", EvidenceRef: "made-up-123"}); httpCode(err) != "evidence_unknown" {
		t.Fatalf("an evidence the hub does not know is refused: %v", err)
	}
	ev, _ := s.RecordRunEvidence(ctx, RunEvidence{RunID: "r1", UserID: "u1", SourceKind: "channel", Summary: "расписание"})
	res, err := s.NoteWithEvidence(ctx, "u1", NoteRequest{On: "case:" + exam.ID, Kind: "mark", Label: "Экзамен по матану", Stakes: "high",
		At: utcAt(2027, 1, 15, 7, 0), EndAt: utcAt(2027, 1, 15, 9, 0), EvidenceRef: ev.ID, Quote: "экзамен 15.01 в 10:00"})
	if err != nil {
		t.Fatal(err)
	}
	if res.ID == "" || len(res.Collisions) != 1 || res.MarginMin == nil || *res.MarginMin != 150 || res.Collisions[0].Severity != CollisionTight {
		t.Fatalf("the note answers with the flight 150 min later: %+v", res)
	}
	fact, err := s.NoteWithEvidence(ctx, "u1", NoteRequest{On: exam.ID, Kind: "fact", Subject: "экзамен", Text: "Экзамен поставили впритык к самолёту", EvidenceRef: ev.ID})
	if err != nil || fact.ID == "" {
		t.Fatalf("fact: %+v %v", fact, err)
	}
	src, _ := s.UpsertSource(ctx, "u1", SourceInput{Kind: "channel", Locator: "tg:-1001", Title: "Курс CS-24"})
	link, err := s.NoteWithEvidence(ctx, "u1", NoteRequest{On: exam.ID, Kind: "link", Rel: RelAboutSource, ToKind: NodeSource, ToID: src.ID, EvidenceRef: "fact:" + fact.ID})
	if err != nil || link.ID == "" {
		t.Fatalf("link: %+v %v", link, err)
	}
	if _, err := s.NoteWithEvidence(ctx, "u2", NoteRequest{On: exam.ID, Kind: "fact", Text: "x", EvidenceRef: ev.ID}); err == nil {
		t.Fatal("another person cannot write with this person's evidence")
	}
}
