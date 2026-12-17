package design

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func parseObj(t *testing.T, s string) *jsvalue.Object {
	t.Helper()
	v, err := jsvalue.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsvalue.Object)
}

func TestReadBoardView(t *testing.T) {
	t.Parallel()
	in := parseObj(t, `{"w":393,"h":700,"y":40,"html":"<p>"}`)
	if v := readBoardView(in, true); v == nil || v.W != 393 || v.H != 700 || v.Y != 40 || v.HTML != "<p>" {
		t.Fatalf("got %+v", v)
	}
	// Markup of one who may not write the board is not opened on the machine.
	if v := readBoardView(in, false); v == nil || v.HTML != "" {
		t.Fatalf("got %+v", v)
	}
	if v := readBoardView(parseObj(t, `{"w":5,"h":700}`), true); v != nil {
		t.Fatalf("got %+v", v)
	}
	if v := readBoardView(nil, true); v != nil {
		t.Fatalf("got %+v", v)
	}
}

func TestSettingsMissing(t *testing.T) {
	t.Parallel()
	props := parseObj(t, `{"screen":"Оплата","cart":1,"nope":true}`)
	state := parseObj(t, `{"controls":[{"name":"screen","value":"Мероприятие"},{"name":"cart","value":1}]}`)
	if got := settingsMissing(state, props); !reflect.DeepEqual(got, []string{"screen", "nope"}) {
		t.Fatalf("got %v", got)
	}
}

// A board with many settings says more than an address may carry: the report is kept whole.
func TestRecordStateKeepsALongReport(t *testing.T) {
	t.Parallel()
	l := &Library{}
	l.live.init()
	long := `{"controls":[{"name":"t","value":"` + strings.Repeat("я", 9000) + `"}]}`
	if !l.RecordState("p", &long) || l.State("p") == nil {
		t.Fatal("the report is lost")
	}
}

func TestVisibleBoardRequiresTheRequestedPage(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"open":true,"board":{"path":"A.dc.html"}}`:  true,
		`{"open":false,"board":{"path":"A.dc.html"}}`: false,
		`{"open":true,"board":{"path":"B.dc.html"}}`:  false,
		`{"open":true}`: false,
	} {
		if visibleBoard(parseObj(t, raw), controlKey("shop", "chat", "A.dc.html")) != want {
			t.Errorf("wrong visibility for %s", raw)
		}
	}
}
