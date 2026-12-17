package design

import (
	"strings"
	"testing"
)

func TestBoardScriptAttributes(t *testing.T) {
	const id = `board"&<`
	const src = `/asset.js?one=1&two="2"`
	for _, body := range []string{withClientAt("", id, false, src), withReadOnlyClient("", id, src), withGuestClient("", id, src, "/vendor/")} {
		if !strings.Contains(body, `data-artifact="board&#34;&amp;&lt;"`) || !strings.Contains(body, `src="/asset.js?one=1&amp;two=&#34;2&#34;"`) {
			t.Fatal("unescaped script attributes")
		}
	}
}
