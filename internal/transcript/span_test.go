package transcript

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func claudeTalk(tag string, n int) string {
	var b strings.Builder
	for i := range n {
		id := fmt.Sprintf("%s-%d", tag, i)
		fmt.Fprintf(&b, `{"type":"user","uuid":"u-%s","timestamp":"2026-10-12T10:00:00.000Z","message":{"role":"user","content":"question %s"}}`+"\n", id, id)
		fmt.Fprintf(&b, `{"type":"assistant","timestamp":"2026-10-12T10:00:01.000Z","message":{"role":"assistant","content":[{"type":"text","text":"answer %s"}]}}`+"\n", id)
	}
	return b.String()
}

func codexTalk(tag string, n int) string {
	var b strings.Builder
	for i := range n {
		id := fmt.Sprintf("%s-%d", tag, i)
		fmt.Fprintf(&b, `{"timestamp":"2026-10-12T10:00:00.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"question %s"}]}}`+"\n", id)
		fmt.Fprintf(&b, `{"timestamp":"2026-10-12T10:00:01.000Z","type":"response_item","payload":{"type":"function_call","name":"lookup","arguments":"{\"q\":\"ls %s\"}","call_id":"call-%s"}}`+"\n", id, id)
		fmt.Fprintf(&b, `{"timestamp":"2026-10-12T10:00:02.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call-%s","output":"files %s"}}`+"\n", id, id)
		fmt.Fprintf(&b, `{"timestamp":"2026-10-12T10:00:03.000Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer %s"}]}}`+"\n", id)
	}
	return b.String()
}

func antigravityTalk(tag string, n int) string {
	var b strings.Builder
	for i := range n {
		id := fmt.Sprintf("%s-%d", tag, i)
		fmt.Fprintf(&b, `{"step_index":%d,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-11-18T15:43:36Z","content":"<USER_REQUEST>question %s</USER_REQUEST>"}`+"\n", 2*i, id)
		fmt.Fprintf(&b, `{"step_index":%d,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","content":"answer %s"}`+"\n", 2*i+1, id)
	}
	return b.String()
}

func entryIDs(entries []*jsvalue.Object) []string {
	var ids []string
	for _, e := range entries {
		ids = append(ids, e.String("id"))
	}
	return ids
}

func allText(entries []*jsvalue.Object) string {
	var b strings.Builder
	for _, e := range entries {
		b.WriteString(e.String("text") + e.String("markdown") + e.String("stdout") + "\n")
	}
	return b.String()
}

// A stretch read page by page from its end holds what a whole read of the file holds of those lines, under the same
// ids, and nothing of what stands before or after it.
func TestASpanIsReadAsTheWholeFileIs(t *testing.T) {
	root := t.TempDir()
	for name, tc := range map[string]struct {
		talk func(string, int) string
		read func(path string, from, before int64, max int, until int64) Chunk
	}{
		"claude": {claudeTalk, func(p string, from, before int64, max int, _ int64) Chunk {
			return ReadClaudeSpan(p, from, before, max)
		}},
		"codex": {codexTalk, func(p string, from, before int64, max int, until int64) Chunk {
			return ReadCodexSpan(p, from, before, max, until, CodexOptions{})
		}},
		"antigravity": {antigravityTalk, func(p string, from, before int64, max int, _ int64) Chunk {
			return ReadAntigravitySpan(p, from, before, max, root)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			first, mid, last := tc.talk("first", 3), tc.talk("mid", 40), tc.talk("last", 3)
			path := filepath.Join(root, name+".jsonl")
			if err := os.WriteFile(path, []byte(first+mid+last), 0o600); err != nil {
				t.Fatal(err)
			}
			from, to := int64(len(first)), int64(len(first)+len(mid))
			whole := tc.read(path, 0, math.MaxInt64, math.MaxInt32, -1)
			head := tc.read(path, 0, from, math.MaxInt32, from)
			span := tc.read(path, from, to, math.MaxInt32, to)
			tail := tc.read(path, to, math.MaxInt64, math.MaxInt32, -1)
			joined := slices.Concat(entryIDs(head.Entries), entryIDs(span.Entries), entryIDs(tail.Entries))
			if got := entryIDs(whole.Entries); !slices.Equal(got, joined) || len(got) == 0 {
				t.Fatalf("the parts are not the whole:\n%v\n%v", got, joined)
			}
			if text := allText(span.Entries); strings.Contains(text, "first-") || strings.Contains(text, "last-") || !strings.Contains(text, "answer mid-39") {
				t.Fatalf("the stretch: %s", text)
			}
			if span.HasMore || span.StartByteOffset != from || span.FileSize != to {
				t.Fatalf("the whole stretch: more %v, start %d of %d, size %d of %d", span.HasMore, span.StartByteOffset, from, span.FileSize, to)
			}
			for _, max := range []int{1, 7, 50} {
				var paged []string
				before := to
				for range 500 {
					c := tc.read(path, from, before, max, to)
					// A page of Codex reads on past its end for the ends of its calls: what it repeats has the ids it had.
					page := slices.DeleteFunc(entryIDs(c.Entries), func(id string) bool { return slices.Contains(paged, id) })
					paged = append(page, paged...)
					if !c.HasMore {
						break
					}
					if c.StartByteOffset >= before || c.StartByteOffset < from {
						t.Fatalf("a page of %d before %d starts at %d", max, before, c.StartByteOffset)
					}
					before = c.StartByteOffset
				}
				if want := entryIDs(span.Entries); !slices.Equal(paged, want) {
					t.Fatalf("pages of %d:\n%v\nwant\n%v", max, paged, want)
				}
			}
			if c := tc.read(path, from, from, 10, to); len(c.Entries) != 0 || c.HasMore {
				t.Fatalf("before the stretch: %+v", c)
			}
			if c := tc.read(path+".gone", from, to, 10, to); len(c.Entries) != 0 || c.HasMore {
				t.Fatalf("a file that is gone: %+v", c)
			}
		})
	}
}

// A call whose answer the next page holds has it in the page of the call too, but not one of the next stretch.
func TestACodexSpanMeetsTheEndsOfItsCalls(t *testing.T) {
	call := `{"timestamp":"2026-10-12T10:00:01.000Z","type":"response_item","payload":{"type":"function_call","name":"lookup","arguments":"{\"q\":\"ls\"}","call_id":"c1"}}` + "\n"
	out := `{"timestamp":"2026-10-12T10:00:02.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c1","output":"files"}}` + "\n"
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(call+out), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := ReadCodexSpan(path, 0, int64(len(call)), 10, -1, CodexOptions{}); !strings.Contains(allText(c.Entries), "files") {
		t.Fatalf("the call's end is not read: %d %v", len(c.Entries), c)
	}
	if c := ReadCodexSpan(path, 0, int64(len(call)), 10, int64(len(call)), CodexOptions{}); strings.Contains(allText(c.Entries), "files") {
		t.Fatalf("the end of another stretch is read: %v", c.Entries)
	}
}

// A page of a long stretch costs about what it holds: a chat of an agent that wrote hundreds of megabytes is read by its
// actor, which has nobody else to wait for it.
func TestAPageOfALongSpanDoesNotReadItWhole(t *testing.T) {
	root := t.TempDir()
	for name, tc := range map[string]struct {
		talk func(string, int) string
		read func(path string, to int64) Chunk
	}{
		"claude": {claudeTalk, func(p string, to int64) Chunk { return ReadBefore(p, to, 50) }},
		"codex": {codexTalk, func(p string, to int64) Chunk {
			return ReadCodexSpan(p, 0, to, 50, to, CodexOptions{})
		}},
		"antigravity": {antigravityTalk, func(p string, to int64) Chunk { return ReadAntigravitySpan(p, 0, to, 50, root) }},
	} {
		cost := func(talks int) uint64 {
			body := strings.Repeat(tc.talk("long", 1), talks)
			path := filepath.Join(root, fmt.Sprintf("%s-%d.jsonl", name, talks))
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			c := tc.read(path, int64(len(body)))
			runtime.ReadMemStats(&after)
			if len(c.Entries) < 50 || !c.HasMore {
				t.Fatalf("%s: %d entries, more %v", name, len(c.Entries), c.HasMore)
			}
			return after.TotalAlloc - before.TotalAlloc
		}
		// Against a shorter stretch, not a number: the race detector makes everything cost more.
		if short, long := cost(30_000), cost(120_000); long > 2*short {
			t.Errorf("%s: a page took %d KB of memory, one of a stretch four times shorter %d KB", name, long>>10, short>>10)
		}
	}
}
