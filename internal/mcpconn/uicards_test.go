package mcpconn

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
)

type pageCaller struct{ result string }

func (p pageCaller) call(_ context.Context, method string, params any) (json.RawMessage, error) {
	return json.RawMessage(p.result), nil
}
func (pageCaller) close() {}

func TestUIResourceOf(t *testing.T) {
	for raw, want := range map[string]string{
		`{"ui":{"resourceUri":"ui://weather/card"}}`: "ui://weather/card",
		`{"ui/resourceUri":"ui://weather/old"}`:      "ui://weather/old",
		`{"ui":{"resourceUri":"https://x"}}`:         "",
		``:                                           "",
	} {
		if got := uiResourceOf(json.RawMessage(raw)); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

func TestReadUIResource(t *testing.T) {
	page, err := readUIResource(context.Background(), pageCaller{`{"contents":[{"uri":"ui://w/c","mimeType":"text/html;profile=mcp-app","text":"<p>hi</p>"}]}`}, "ui://w/c")
	if err != nil || page != "<p>hi</p>" {
		t.Fatalf("text page: %q %v", page, err)
	}
	blob := base64.StdEncoding.EncodeToString([]byte("<b>x</b>"))
	page, err = readUIResource(context.Background(), pageCaller{`{"contents":[{"mimeType":"text/html","blob":"` + blob + `"}]}`}, "ui://w/c")
	if err != nil || page != "<b>x</b>" {
		t.Fatalf("blob page: %q %v", page, err)
	}
	if _, err := readUIResource(context.Background(), pageCaller{`{"contents":[{"mimeType":"image/png","blob":"AA=="}]}`}, "ui://w/c"); err == nil {
		t.Fatal("a picture is no page")
	}
}

func TestUICards(t *testing.T) {
	u := &UICards{Dir: t.TempDir()}
	id, err := u.Put(UICard{HTML: "<p>1</p>", Connection: "weather", Tool: "forecast", URI: "ui://weather/card"})
	if err != nil || len(id) != 32 {
		t.Fatalf("put: %q %v", id, err)
	}
	again, _ := u.Put(UICard{HTML: "<p>1</p>", Connection: "weather", Tool: "forecast", URI: "ui://weather/card"})
	if again != id {
		t.Fatal("the same page keeps its id")
	}
	c, err := u.Get(id)
	if err != nil || c.HTML != "<p>1</p>" || c.Tool != "forecast" {
		t.Fatalf("get: %+v %v", c, err)
	}
	if _, err := u.Get("../etc/passwd"); err == nil {
		t.Fatal("a path is no id")
	}
}
