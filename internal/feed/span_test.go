package feed

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/transcript"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func entryIDs(es []wire.Entry) (ids []string) {
	for _, e := range es {
		ids = append(ids, e.ID)
	}
	return ids
}

func rawIDs(es []*jsvalue.Object) (ids []string) {
	for _, e := range es {
		ids = append(ids, e.String("id"))
	}
	return ids
}

// recordings is one recorded or written transcript of each agent.
func recordings(t *testing.T) map[string]Span {
	codex, err := filepath.Abs(filepath.Join("..", "transcript", "testdata", "codex", "corpus", "basic.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]Span{
		"claude": {Provider: wire.ProviderClaude, Path: write(t, conversation(24))},
		"codex":  {Provider: wire.ProviderCodex, Path: codex},
	}
}

func sourceOf(s Span) Source {
	if s.Provider == wire.ProviderCodex {
		return &CodexSource{Path: s.Path}
	}
	return &ClaudeSource{Path: s.Path}
}

func size(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// pages reads a stretch from its end, the byte before, back, n entries a page.
func pages(t *testing.T, read func(before int64, n int) transcript.Chunk, before int64, n int) (ids []string) {
	t.Helper()
	for range 10_000 {
		c := read(before, n)
		// A page of Codex reads on past its end for the ends of its calls: what it repeats has the names it had.
		ids = append(slices.DeleteFunc(rawIDs(c.Entries), func(id string) bool { return slices.Contains(ids, id) }), ids...)
		if !c.HasMore {
			return ids
		}
		if len(c.Entries) == 0 || c.StartByteOffset >= before {
			t.Fatalf("a page before %d gave %d entries from %d and says there is more", before, len(c.Entries), c.StartByteOffset)
		}
		before = c.StartByteOffset
	}
	t.Fatal("the pages never end")
	return nil
}

// A chat whose agent left its session and came back to it holds two stretches of one transcript: each is read by pages
// of any size with the entries of its own lines, under the names a read of the whole file gives them.
func TestAStretchOfATranscriptIsReadByPages(t *testing.T) {
	for name, s := range recordings(t) {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(s.Path)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.SplitAfter(strings.TrimSuffix(string(raw), "\n"), "\n")
			mid, end := int64(len(strings.Join(lines[:len(lines)/2], ""))), int64(len(raw))
			first, second := s, s
			first.To, second.From, second.To = mid, mid, end
			live := NewFrom(sourceOf(s), second)
			live.Tail(1)
			for _, n := range []int{1, 3, 10, math.MaxInt32} {
				one, two := pages(t, first.Read, mid, n), pages(t, second.Read, end, n)
				if len(one) == 0 || len(two) == 0 {
					t.Fatalf("pages of %d: %d and %d entries", n, len(one), len(two))
				}
				for _, id := range one {
					if slices.Contains(two, id) {
						t.Fatalf("pages of %d: %s is in both stretches", n, id)
					}
				}
				if first := pages(t, first.Read, mid, math.MaxInt32); !slices.Equal(one, first) {
					t.Fatalf("pages of %d:\n%v, want\n%v", n, one, first)
				}
				// The stretch the agent is on now is the same one, read through its live source.
				if got := pages(t, func(before int64, n int) transcript.Chunk {
					if before == end {
						return live.Tail(n)
					}
					return live.Before(before, n)
				}, end, n); !slices.Equal(got, two) {
					t.Fatalf("pages of %d of the live stretch: %v, want %v", n, got, two)
				}
			}
			if c := live.Before(mid, 5); len(c.Entries) != 0 || c.HasMore {
				t.Fatalf("before the live stretch: %d entries, more %v", len(c.Entries), c.HasMore)
			}
		})
	}
}

// A transcript cut shorter than where the stretch begins has nothing of it; one read from its first line is not limited.
func TestALiveStretchOfAFileThatWasCutIsEmpty(t *testing.T) {
	path := write(t, conversation(2))
	src := &ClaudeSource{Path: path}
	if NewFrom(src, Span{Provider: wire.ProviderClaude, Path: path}) != Source(src) {
		t.Fatal("a stretch from the start is the transcript itself")
	}
	c := NewFrom(src, Span{Provider: wire.ProviderClaude, Path: path, From: 1 << 20}).Tail(10)
	if len(c.Entries) != 0 || c.HasMore || c.StartByteOffset != 1<<20 || c.FileSize != 1<<20 {
		t.Fatalf("a cut file: %+v", c)
	}
}

// two is a source of two transcripts of different agents, given one at a time, as a chat that went from one to the other
// has it.
type two struct {
	past, live []*jsvalue.Object
}

func (s *two) Tail(int) transcript.Chunk {
	return transcript.Chunk{Entries: s.live, StartByteOffset: 100, FileSize: 200, HasMore: true}
}

func (s *two) Before(before int64, _ int) transcript.Chunk {
	if before > 100 {
		return transcript.Chunk{Entries: s.live, StartByteOffset: 100, FileSize: 200, HasMore: true}
	}
	return transcript.Chunk{Entries: s.past, StartByteOffset: 0, FileSize: 200}
}

func (s *two) Since() transcript.Incremental { return transcript.Incremental{NewOffset: 200} }

// parsed is a transcript's entries as one of the chat's sources gives them: with their agent, and named by their place in
// the whole history, from the number on.
func parsed(t *testing.T, p wire.Provider, path string, from int64) []*jsvalue.Object {
	es := Span{Provider: p, Path: path, To: -1}.Read(size(t, path), math.MaxInt32).Entries
	if len(es) == 0 {
		t.Fatal("nothing read")
	}
	for i, e := range es {
		SetProvider(e, p)
		e.Set("id", wire.OffsetEntryID(from+int64(i), 0))
	}
	return es
}

// The turns of a chat that two agents worked in are each their own agent's, the turn the first left open ends with it,
// and a feed that was put down at rest comes back with both.
func TestAFeedOfTwoAgentsNamesEachTurnsAuthor(t *testing.T) {
	recs := recordings(t)
	build := func() *Feed {
		open := `{"type":"user","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"do it"}}` + "\n"
		past := append(parsed(t, wire.ProviderClaude, write(t, conversation(3)+open), 0), EndOfTurn(wire.OffsetEntryID(999, 0), 1_760_263_260_000))
		return New("c1", wire.ProviderCodex, &two{past: past, live: parsed(t, wire.ProviderCodex, recs["codex"].Path, 1000)})
	}
	f := build()
	f.LoadAll()
	ts, _, before := f.Snapshot(100)
	if before != nil || len(ts) < 5 {
		t.Fatalf("%d turns, cursor %v", len(ts), before)
	}
	for i, turn := range ts {
		want := wire.ProviderCodex
		if i < 4 {
			want = wire.ProviderClaude
		}
		if turn.Author.Provider != want {
			t.Errorf("turn %d is of %s, want %s", i, turn.Author.Provider, want)
		}
		if i == 3 && (turn.EndedAt == nil || turn.Status == wire.TurnLive) {
			t.Errorf("the turn the first agent left open: %s", turn.Status)
		}
	}
	if whole := Whole("c1", wire.ProviderCodex, build().src); len(whole) != len(ts) {
		t.Errorf("a whole read has %d turns, want %d", len(whole), len(ts))
	}
	endOpen(f)
	want := view(f)
	if !f.Release() {
		t.Fatal("not at rest")
	}
	if got := view(f); got != want {
		t.Fatalf("after the rest: %s", firstDiff(want, got))
	}
}

// An agent that reads a chat whole goes back from its end by the entries: with any page and any window every entry of
// every turn is met once, in order.
func TestEntriesBeforeWalkTheWholeChat(t *testing.T) {
	path := write(t, conversation(40))
	whole := New("c1", wire.ProviderClaude, &ClaudeSource{Path: path})
	whole.LoadAll()
	all := entryIDs(whole.b.entries)
	for _, window := range []int64{700, 5_000, 1 << 30} {
		for _, limit := range []int{1, 7, 60, 1000} {
			f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: path})
			f.window = window
			f.Load()
			var got []string
			cursor := ""
			for {
				es, more, ok := f.EntriesBefore(cursor, limit)
				if !ok || len(es) > limit || more && len(es) != limit {
					t.Fatalf("window %d, by %d, before %q: %d entries, more %v, ok %v", window, limit, cursor, len(es), more, ok)
				}
				got = append(entryIDs(es), got...)
				if !more {
					break
				}
				cursor = es[0].ID
			}
			if !slices.Equal(got, all) {
				t.Fatalf("window %d, by %d: %d entries, want %d", window, limit, len(got), len(all))
			}
		}
	}
	// A page of all that the feed holds is not the start of the chat, wherever the read began: in a turn or at its start.
	for window := int64(600); window < 1500; window += 7 {
		f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: path})
		f.window = window
		f.Load()
		held := len(f.b.entries) - f.b.byID[f.b.turns[f.lead()].rec.ID]
		if es, more, ok := f.EntriesBefore("", held); !ok || !more || len(es) != held {
			t.Fatalf("window %d: a page of all %d entries held: %d, more %v", window, held, len(es), more)
		}
	}
	// A cursor older than what the feed holds, as after a restart of the runtime.
	f := New("c1", wire.ProviderClaude, &ClaudeSource{Path: path})
	f.window = 700
	f.Load()
	if es, more, ok := f.EntriesBefore(all[9], 4); !ok || !more || !slices.Equal(entryIDs(es), all[5:9]) {
		t.Fatalf("before an entry far back: %v %v %v", entryIDs(es), more, ok)
	}
	if _, _, ok := f.EntriesBefore("nowhere", 4); ok {
		t.Fatal("an entry the chat does not have was found")
	}
}
