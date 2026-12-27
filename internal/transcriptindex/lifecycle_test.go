package transcriptindex

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReseatKeepsPrefetchedRangeExactlyOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	text := line("user", 1)
	appendTo(t, path, text)
	ix := New(Options{})
	q := ix.Queue(path, "feed", 0)
	defer q.Close()
	q.Seat(0)
	sibling := ix.Subscribe(path, "meta", &collector{})
	defer sibling.Close()
	sibling.Seat(0, 0)
	sibling.Sync(true)
	// A second tail read ended at the old offset while the sibling filled q.
	// Rewinding its subscriber but keeping q.buf used to duplicate this line.
	q.Seat(0)
	data, from, partial, state := q.Take()
	if state != Fresh || from != 0 || partial || string(data) != text {
		t.Fatalf("first take %q @ %d, %v, %v", data, from, partial, state)
	}
	if n := ix.Counters(); n.Opens != 1 || n.Bytes != int64(len(text)) {
		t.Fatalf("read a prefetched range again: %+v", n)
	}
	if more, _, _, _ := q.Take(); len(more) != 0 {
		t.Fatal("same line returned twice")
	}
}

func TestReadLongAndSplitLinesOncePerLook(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	text := line("a", 0) + line(strings.Repeat("x", 8192), 1) + strings.Repeat(line("b", 2), 50)
	appendTo(t, path, text+"incomplete")
	ix := New(Options{Block: 64})
	q := ix.Queue(path, "feed", 0)
	defer q.Close()
	q.Seat(0)
	data, _, partial, st := q.Take()
	if st != Fresh || !partial || string(data) != text {
		t.Fatalf("%d bytes, partial %v, state %v", len(data), partial, st)
	}
	if n := ix.Counters(); n.Bytes != int64(len(text+"incomplete")) || n.Opens != 1 {
		t.Fatalf("reread a block prefix: %+v", n)
	}
	appendTo(t, path, " line\n")
	rest, from, partial, st := q.Take()
	if st != Fresh || partial || from != int64(len(text)) || string(rest) != "incomplete line\n" {
		t.Fatalf("suffix %q from %d, %v %v", rest, from, partial, st)
	}
}

func TestLastSlowQueueStopsUnneededReads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	appendTo(t, path, strings.Repeat("1234567\n", 1024))
	ix := New(Options{Block: 64})
	q := ix.Queue(path, "tiny", 32)
	defer q.Close()
	q.Seat(0)
	if _, _, _, st := q.Take(); st != Lost {
		t.Fatal(st)
	}
	if n := ix.Counters(); n.Bytes != 64 || n.Overflows != 1 {
		t.Fatalf("read past the only lost subscriber: %+v", n)
	}
}

func TestCloseReleasesSubscriberAndPassivePlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.jsonl")
	appendTo(t, path, line("event", 1))
	ix := New(Options{})
	live := ix.Subscribe(path, "live", &collector{})
	live.Seat(0, 0)
	fo := ix.Follower("passive", 0)
	fo.Seat(path, 0)
	slow := ix.Queue(path, "slow", 0)
	slow.Seat(0)
	live.Sync(true)
	backing := live.f.subs
	slow.Close()
	if backing[len(backing)-1] != nil || slow.sub.sink != nil {
		t.Fatal("file retained a closed subscriber")
	}
	if fo.Places() != 1 {
		t.Fatal("lost the live follower")
	}
	live.Close()
	if fo.Places() != 0 || ix.Counters().Files != 0 {
		t.Fatal("a closed file held its passive buffer until a future sweep")
	}
	again := ix.Subscribe(path, "again", &collector{})
	defer again.Close()
	again.Seat(0, 0)
	fo.Seat(path, 0)
	if data, _, ok := fo.Take(path, 0); !ok || string(data) != line("event", 1) {
		t.Fatalf("follower failed to resubscribe: %q", data)
	}
}
