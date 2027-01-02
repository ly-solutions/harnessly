package datamove

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/delivery"
)

func deliveryRecord(name string) string {
	return delivery.Link(delivery.Info{Path: "/sample/" + name, Name: name, Title: "Отчёт", Mime: "text/plain", Size: 7, SHA256: shaOf(name)})
}

func TestDeliveryRecordsAcrossBuffersStayOnTheirOwnLine(t *testing.T) {
	file := filepath.Join(t.TempDir(), "history.jsonl")
	first := strings.ReplaceAll(deliveryRecord("one"), "&", `\u0026`)
	second := deliveryRecord("two")
	typed := deliveryRecord("ignored")
	for _, marker := range []string{string(toolResult), string(callOutput)} {
		var log strings.Builder
		for i := range 64 {
			// Put the tool marker and each part of the link across a
			// boundary. The link can precede its marker in a JSON object.
			log.WriteString(strings.Repeat("x", i) + marker + " " + first + "\n")
			log.WriteString(strings.Repeat("y", i) + second + " " + marker + "\n")
			log.WriteString(marker + strings.Repeat("a", 120) + "\n" + typed + "\n")
		}
		log.WriteString(strings.Repeat("a", 1<<20) + marker + " " + first + " " + second)
		write(t, file, log.String())
		for _, size := range []int{16, 64, 1 << 20} {
			rows, err := scanTranscript(t.Context(), bufio.NewReaderSize(nil, size), file)
			if err != nil || len(rows) != 130 {
				t.Fatalf("marker %s buffer %d: %v, %d rows", marker, size, err, len(rows))
			}
			for i, row := range rows {
				name := []string{"one", "two"}[i%2]
				if row.Name != name || row.Sha256 != shaOf(name) || row.Path != "/sample/"+name || row.RecordedSize != 7 || row.Mime != "text/plain" {
					t.Fatalf("record %d: %+v", i, row)
				}
			}
		}
	}
}

func TestDeliveredInventoryReleasesRetiredPathsAndRechecksReplacements(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "one.jsonl")
	stamp := time.Unix(1_800_000_000, 0)
	put := func(file, name string) {
		t.Helper()
		write(t, file, string(toolResult)+" "+deliveryRecord(name)+"\n")
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	put(path, "abc")
	paths := []string{path, path}
	d := &Delivered{Transcripts: func(context.Context) []string { return paths }, Pause: time.Nanosecond}
	check := func(want string) {
		t.Helper()
		items, err := d.List(t.Context())
		if err != nil || len(items) != 1 || items[0].Name != want || len(d.seen) != 1 {
			t.Fatalf("want %s, got %+v, %v", want, items, err)
		}
	}
	check("abc")
	check("abc")
	// A replacement can have the same size and timestamp but a new inode.
	next := filepath.Join(dir, "replacement.jsonl")
	put(next, "def")
	if err := os.Rename(next, path); err != nil {
		t.Fatal(err)
	}
	check("def")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	paths = nil
	if _, err := d.List(cancelled); !errors.Is(err, context.Canceled) || len(d.seen) != 1 {
		t.Fatalf("cancelled scan changed cache: %v", err)
	}
	if got, err := d.List(t.Context()); err != nil || len(got) != 0 || len(d.seen) != 0 {
		t.Fatal("removed transcript still held")
	}
	paths = []string{path}
	check("def")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := d.List(t.Context()); err != nil || len(got) != 0 || len(d.seen) != 0 {
		t.Fatal("missing transcript still held")
	}
}

func TestSharedTranscriptsKeepLastDeliveryMetadata(t *testing.T) {
	dir := t.TempDir()
	first, second := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	link := func(name string) string {
		return string(callOutput) + " " + delivery.Link(delivery.Info{Path: "/example/" + name, Name: name, Size: 1, SHA256: shaOf("same bytes")})
	}
	write(t, first, link("first"))
	write(t, second, link("second"))
	d := &Delivered{Transcripts: func(context.Context) []string { return []string{first, second, first} }, Pause: time.Nanosecond}
	for range 2 {
		items, err := d.List(t.Context())
		if err != nil || len(items) != 1 || items[0].Name != "first" || len(d.seen) != 2 {
			t.Fatalf("shared path order changed: %+v, %v", items, err)
		}
	}
}

func TestTranscriptScanStopsBeforeReadingACancelledRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	file := filepath.Join(t.TempDir(), "history.jsonl")
	write(t, file, string(toolResult)+" "+deliveryRecord("unsent"))
	if _, err := scanTranscript(ctx, bufio.NewReaderSize(nil, 16), file); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func deliveryBenchmarkPaths(b *testing.B) []string {
	b.Helper()
	dir := b.TempDir()
	var paths []string
	for i := range 64 {
		file := filepath.Join(dir, fmt.Sprintf("chat-%d.jsonl", i))
		line := string(callOutput) + " " + deliveryRecord("item") + "\n"
		if i == 0 {
			line = string(toolResult) + strings.Repeat("a", 3<<20) + "\n" + line
		}
		if err := os.WriteFile(file, []byte(line), 0600); err != nil {
			b.Fatal(err)
		}
		paths = append(paths, file)
	}
	return paths
}

func BenchmarkDeliveredTranscripts(b *testing.B) {
	paths := deliveryBenchmarkPaths(b)
	b.ReportAllocs()
	for b.Loop() {
		r := bufio.NewReaderSize(nil, 1<<20)
		for _, file := range paths {
			if out, err := scanTranscript(b.Context(), r, file); err != nil || len(out) != 1 {
				b.Fatalf("file: %v, items: %d", err, len(out))
			}
		}
	}
}
