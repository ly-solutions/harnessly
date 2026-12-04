package design

import (
	"context"
	"strings"
	"testing"
	"time"
)

// A site board's thread: a pin, a reply under it, a reaction turned on and off, «Решено», the agent's
// words, and the board's shared settings.
func TestSiteCommentThread(t *testing.T) {
	l := testLibrary(t, legacyLibrary(t))
	anna := DeckPerson{Name: "Анна", Email: "anna@example.com"}
	root, err := l.AddSiteComment("admin", anna, SiteCommentSpec{Board: "All.dc.html", X: 10, Y: 20, Block: "Шапка",
		Text: "Кнопку левее @Пётр", Mentions: []DeckPerson{{Name: "Пётр", Email: "Petr@Example.com"}, {Name: "Анна", Email: "anna@example.com"}}, Agent: true})
	if err != nil {
		t.Fatal(err)
	}
	if root.View != DeckCommentSite || len(root.Mentions) != 1 || root.Mentions[0].Email != "petr@example.com" || !root.Agent {
		t.Fatalf("root: %+v", root)
	}
	if _, err := l.AddSiteComment("admin", anna, SiteCommentSpec{Board: "../x", X: 1, Y: 1, Text: "x"}); err == nil {
		t.Error("a board outside the project was taken")
	}
	reply, err := l.AddSiteComment("admin", DeckPerson{Name: "harnessly"}, SiteCommentSpec{Parent: root.ID, Text: "Поправил", ByAgent: true})
	if err != nil || reply.Board != "All.dc.html" || reply.Parent != root.ID {
		t.Fatalf("reply: %+v %v", reply, err)
	}
	if _, err := l.AddSiteComment("admin", anna, SiteCommentSpec{Parent: reply.ID, Text: "nested"}); err == nil {
		t.Error("a reply to a reply was taken")
	}
	if _, err := l.ChangeSiteComment("admin", root.ID, anna, nil, "👍"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.ChangeSiteComment("admin", root.ID, anna, nil, "💩"); err == nil {
		t.Error("an unknown reaction was taken")
	}
	got := l.ReadSiteComments("admin", "All.dc.html", anna)
	if len(got) != 2 || len(got[0].Reactions) != 1 || !got[0].Reactions[0].Mine || got[0].Reactions[0].Count != 1 {
		t.Fatalf("read: %+v", got)
	}
	if other := l.ReadSiteComments("admin", "", DeckPerson{Name: "Ксения", Email: "k@example.com"}); other[0].Reactions[0].Mine {
		t.Error("another person's reaction read as mine")
	}
	if _, err := l.ChangeSiteComment("admin", root.ID, anna, nil, "👍"); err != nil {
		t.Fatal(err)
	}
	yes := true
	c, err := l.ChangeSiteComment("admin", root.ID, anna, &yes, "")
	if err != nil || !c.Resolved || len(c.Reactions) != 0 {
		t.Fatalf("resolve: %+v %v", c, err)
	}
	if _, err := l.ChangeSiteComment("admin", reply.ID, anna, &yes, ""); err == nil {
		t.Error("a reply was resolved alone")
	}
	text := siteAgentText("admin", "Admin", root, root)
	if !strings.Contains(text, "harnessly design comments reply admin "+root.ID) || !strings.Contains(text, "Шапка") {
		t.Errorf("agent text: %s", text)
	}

	if _, err := l.SetSiteProps("admin", "All.dc.html", map[string]SitePropValue{"theme": "dark", "count": 3.0, "bad": []any{1}}, false, "Анна"); err != nil {
		t.Fatal(err)
	}
	p := l.ReadSiteProps("admin")
	if v := p.Boards["All.dc.html"]; len(v) != 2 || v["theme"] != "dark" || v["count"] != 3.0 || p.By != "Анна" {
		t.Fatalf("props: %+v", p)
	}
	if _, err := l.SetSiteProps("admin", "All.dc.html", map[string]SitePropValue{}, false, "Анна"); err != nil {
		t.Fatal(err)
	}
	if p := l.ReadSiteProps("admin"); len(p.Boards) != 0 {
		t.Fatalf("cleared: %+v", p)
	}
}

// A reply reaches the people of its thread: the answer names them, its first comment's author first.
func TestSiteReplyNamesTheThreadsPeople(t *testing.T) {
	l, _ := migratedLibrary(t)
	anna := DeckPerson{Name: "Anna", Email: "Anna@Example.com"}
	petr := DeckPerson{Name: "Petr", Email: "petr@example.com"}
	root, err := l.AddSiteComment("admin", anna, SiteCommentSpec{Board: "All.dc.html", X: 1, Y: 1, Text: "Почему так?"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.AddSiteComment("admin", petr, SiteCommentSpec{Parent: root.ID, Text: "Так задумано"}); err != nil {
		t.Fatal(err)
	}
	got := l.threadPeople("admin", root.ID)
	if len(got) != 2 || got[0].Email != "anna@example.com" || got[1].Email != "petr@example.com" {
		t.Fatalf("%+v", got)
	}
}

// a read that waits on a design's comments wakes at the next comment, and only waits as long as asked.
func TestSiteCommentsReadWaitsForAChange(t *testing.T) {
	l := testLibrary(t, legacyLibrary(t))
	anna := DeckPerson{Name: "Анна", Email: "anna@example.com"}
	before := commentsSig(l.ReadSiteComments("admin", "", anna))
	woke := make(chan bool, 1)
	go func() { woke <- l.waitComments(context.Background(), "admin", 5*time.Second) }()
	time.Sleep(100 * time.Millisecond)
	if _, err := l.AddSiteComment("admin", anna, SiteCommentSpec{Board: "All.dc.html", X: 1, Y: 1, Text: "Новый"}); err != nil {
		t.Fatal(err)
	}
	select {
	case ok := <-woke:
		if !ok {
			t.Fatal("the wait ended without the change")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the wait did not wake")
	}
	if commentsSig(l.ReadSiteComments("admin", "", anna)) == before {
		t.Fatal("the list's name did not change")
	}
	if l.waitComments(context.Background(), "admin", 50*time.Millisecond) {
		t.Fatal("a wait with no change said it saw one")
	}
}

func TestSiteGuestCommentResolution(t *testing.T) {
	l := testLibrary(t, legacyLibrary(t))
	anna := DeckPerson{Name: "Анна", Email: "anna@example.com"}
	list, guests := l.readSiteCommentsAndGuests("admin", "", anna)
	if len(guests) != 0 {
		t.Fatalf("initial guests: %v", guests)
	}
	before := commentsSigWithGuests(list, guests)

	done, err := l.ResolveSiteGuestComment("admin", "g-42", anna, true)
	if err != nil || done.ID != "g-42" || !done.Resolved {
		t.Fatalf("resolve guest: %+v %v", done, err)
	}
	list, guests = l.readSiteCommentsAndGuests("admin", "", anna)
	if len(guests) != 1 || guests[0] != "g-42" {
		t.Fatalf("resolved guests: %v", guests)
	}
	if commentsSigWithGuests(list, guests) == before {
		t.Fatal("sig did not change on guest resolve")
	}

	done, err = l.ResolveSiteGuestComment("admin", "g-42", anna, false)
	if err != nil || done.Resolved {
		t.Fatalf("reopen guest: %+v %v", done, err)
	}
	_, guests = l.readSiteCommentsAndGuests("admin", "", anna)
	if len(guests) != 0 {
		t.Fatalf("after reopen: %v", guests)
	}
	if _, err := l.ResolveSiteGuestComment("admin", "bad", anna, true); err == nil {
		t.Fatal("non-guest id was accepted")
	}
}
