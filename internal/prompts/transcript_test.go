package prompts

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func record(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func answer(id string) string {
	return record(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "content": "ok"}}}})
}

func TestReadTranscriptTail(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.jsonl")
	_ = os.WriteFile(small, []byte("a\nb\n"), 0o600)
	if lines, ok := ReadTranscriptTail(small); !ok || !reflect.DeepEqual(lines, []string{"a", "b", ""}) {
		t.Fatalf("small: %q", lines)
	}
	big := filepath.Join(dir, "big.jsonl")
	_ = os.WriteFile(big, []byte(strings.Repeat("x", 100)+"\n"+strings.Repeat("y", transcriptTailBytes)+"\nlast"), 0o600)
	lines, ok := ReadTranscriptTail(big)
	if !ok || len(lines) != 1 || lines[0] != "last" {
		t.Fatalf("big: %d lines", len(lines))
	}
	if _, ok := ReadTranscriptTail(filepath.Join(dir, "none")); ok {
		t.Error("a missing file read")
	}
}
