package dot

import (
	"encoding/json"
	"testing"
)

func TestCalendarMediaResults(t *testing.T) {
	tests := []struct {
		title string
		raw   string
		want  string
	}{
		{"meeting", `{"kind":"meeting","meeting":{"startsAt":1800000000000,"endsAt":1799999999999,"locationUrl":"javascript:alert(1)","joinUrl":"https://example.com/meet","participants":[{"name":"Ника","confirmed":true},{"name":" "}],"prep":[" a ","b","c","d"],"artifacts":[{"kind":"board","title":" Варианты ","url":"https://example.com/board"},{"kind":"draft","title":"Unsafe","url":"javascript:alert(1)"}]}}`,
			`{"meeting":{"artifacts":[{"kind":"board","title":"Варианты","url":"https://example.com/board"}],"startsAt":1800000000000,"joinUrl":"https://example.com/meet","participants":[{"name":"Ника","confirmed":true}],"prep":["a","b","c"]},"kind":"meeting"}`},
		{"agenda", `{"kind":"agenda","agenda":[{"startsAt":1800000000001,"title":"Focus","tone":"focus"},{"startsAt":1800000000000,"title":"Deadline","tone":"deadline"},{"startsAt":-1,"title":"Invalid"}]}`,
			`{"agenda":[{"startsAt":1800000000000,"title":"Deadline","tone":"deadline"},{"startsAt":1800000000001,"title":"Focus","tone":"focus"}],"kind":"agenda"}`},
		{"files", `{"kind":"files","files":[{"name":"plan.pdf","url":"https://example.com/plan.pdf"},{"name":"invalid","url":"https://user@example.com/invalid"}]}`,
			`{"files":[{"name":"plan.pdf","url":"https://example.com/plan.pdf"}],"kind":"files"}`},
		{"media", `{"kind":"media","media":[{"kind":"video","url":"https://example.com/clip.mp4","previewUrl":"http://example.com/preview"},{"kind":"embed","url":"https://example.com/embed"}]}`,
			`{"media":[{"kind":"video","url":"https://example.com/clip.mp4"}],"kind":"media"}`},
	}
	for _, tt := range tests {
		t.Run(tt.title, func(t *testing.T) {
			result := decodeResult(tt.raw)
			if result != nil {
				// The tree of primitives is checked in legacy_tree_test.go; here only the flat fields.
				result.Tree = nil
			}
			got, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}
