package msgindex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestIndexTextMatchesClippedTokens(t *testing.T) {
	var ix Index
	ix.reset()
	want := make(map[string][]uint32)
	for id, text := range []string{
		"Ёж, ЕЖ, ёж! deploy-01 deploy_01 ０１",
		"\xffЁж\nDEPLOY\tİı Σς 𐐀𐐨, 東京 / 123;е\u0308ж",
		"",
		strings.Repeat("𐐀", wordMax) + " " + strings.Repeat("Ю", wordMax+1) + "_tail",
		strings.Repeat("🧭", TextMax-wordMax) + strings.Repeat("Я", wordMax+1) + " ignored",
		strings.Repeat("g", TextMax+5),
		strings.Repeat("Ёж ", TextMax/2) + "ignored",
	} {
		for _, word := range Tokens(clip(text)) {
			want[word] = append(want[word], uint32(id))
		}
		ix.indexText(text, uint32(id))
		if !reflect.DeepEqual(ix.terms, want) {
			t.Fatalf("document %d: postings %v, want %v", id, ix.terms, want)
		}
	}
}

func TestLoadKeepsWholeLogRecordsAndOffsets(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "messages.jsonl")
	// Both a complete record and the torn tail cross the reader's buffer.
	pad := strings.Repeat("x", (1<<20)+13)
	whole := strings.Join([]string{
		`{"k":"p","c":"a","e":"one","t":1,"r":"user","x":"replaced"}`,
		`{"k":"p","c":"b","e":"two","x":"deleted"}`,
		`{"k":"m","c":"b","s":7}`,
		`{"k":"d","c":"b"}`,
		`{"k":"p","c":"a","e":"bad","t":"wrong","u":"old","r":"agent","x":"invalid"}`,
		`{"k":"p","padding":"` + pad + `","c":"a","e":"one","x":"Ёжик ЕЖИК"}`,
		`{"k":"m","c":"a","s":42}`,
		`{"k":"m","c":"empty"}`,
		`{"k":"p","c":"a","e":"three","t":3,"r":"user","u":"turn","x":"after\nline"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(whole+`{"k":"p","x":"`+pad), 0o600); err != nil {
		t.Fatal(err)
	}
	ix, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ix.Close()
	if raw, err := os.ReadFile(path); err != nil || string(raw) != whole {
		t.Fatalf("whole records changed or tail not removed: length %d, want %d, err %v", len(raw), len(whole), err)
	}
	want := []Doc{
		{Conv: "a", Entry: "one", Text: "Ёжик ЕЖИК"},
		{Conv: "a", Entry: "three", At: 3, Role: RoleUser, Turn: "turn", Text: "after\nline"},
	}
	if got := ix.Messages("a"); !reflect.DeepEqual(got, want) || ix.Count() != 2 || ix.Read("b") {
		t.Fatalf("after replay: %+v, count %d", got, ix.Count())
	}
	for conv, size := range map[string]int64{"a": 42, "empty": 0} {
		if got, ok := ix.Size(conv); !ok || got != size {
			t.Errorf("size of %s: %d %v", conv, got, ok)
		}
	}
	for _, q := range []string{"replaced", "invalid", "deleted"} {
		if got := ix.Search(q, Options{}); len(got) != 0 {
			t.Errorf("unexpected hit for %q: %+v", q, got)
		}
	}
	ix.Put(Doc{Conv: "a", Entry: "four", At: 4, Text: "ежик after"})
	if got := ix.Search("еж", Options{}); len(got) != 2 || got[0].Entry != "four" || got[1].Entry != "one" {
		t.Fatalf("postings after append: %+v", got)
	}
}

// A restart over a mix of short and full-length messages, repeated
// words, distinct identifiers, replacements and cursor updates.
func BenchmarkLoadMessages(b *testing.B) {
	path := filepath.Join(b.TempDir(), "messages.jsonl")
	f, err := os.Create(path)
	if err != nil {
		b.Fatal(err)
	}
	enc := json.NewEncoder(f)
	write := func(l line) {
		if err := enc.Encode(l); err != nil {
			b.Fatal(err)
		}
	}
	const total = 1536
	const paragraph = "Пример ответа. Проверка очереди: send HTTP/2 task_id 123 и ещё один вызов API.\n"
	short := strings.Repeat(paragraph, 8)
	long := clip(strings.Repeat(paragraph, TextMax/len([]rune(paragraph))+1))
	for i := 0; i < total; i++ {
		d := Doc{Conv: fmt.Sprintf("c%d", i%64), Entry: fmt.Sprintf("e%d", i), Role: RoleAgent, At: int64(i),
			Text: fmt.Sprintf("Проверить request%d\n%s", i, short)}
		if i%32 == 0 {
			d.Text = long
		}
		write(line{K: "p", Doc: d})
		if i%8 == 1 {
			d.Text = "Updated " + d.Text
			write(line{K: "p", Doc: d})
		}
		if i%4 == 0 {
			write(line{K: "m", Doc: Doc{Conv: d.Conv}, Size: int64(i)})
		}
	}
	if err := f.Close(); err != nil {
		b.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(st.Size())
	b.ReportAllocs()
	for b.Loop() {
		ix := &Index{path: path}
		ix.reset()
		if err := ix.load(); err != nil {
			b.Fatal(err)
		}
		if ix.Count() != total || len(ix.terms["проверка"]) != total+total/8 {
			b.Fatal("incomplete replay")
		}
	}
}
