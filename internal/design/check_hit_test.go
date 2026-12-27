package design

import (
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// The same markup fits on desktop. On the phone a transparent layer covers
// Next and a working tab handler opens the wrong panel.
const hitBoard = `<!doctype html>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'">
<style>
  button { min-height: 36px }
  .wrap { display: inline-block; position: relative }
  @media(max-width: 500px) { .wrap::after { content: ''; position: absolute; inset: 0; opacity: 0 } }
</style>
<button disabled>Disabled</button><button style="visibility:hidden">Hidden</button>
<div class="wrap"><button id="next"><span>Далее</span></button></div>
<button id="tab" role="tab" aria-controls="right">Seats</button>
<div id="right" hidden>Two seats</div><div id="wrong" hidden>Other screen</div>
<button aria-label="Оплатить">Next</button><button>Delete</button>
<form><button>Жми</button></form>
<div id="host"></div>
<script>
  const log = [];
  document.addEventListener('click', e => log.push(e.composedPath()[0].closest('button')?.id + ':' + (e.isTrusted && e.pointerType)));
  document.getElementById('tab').onclick = () => {
    document.getElementById(innerWidth > 500 ? 'right' : 'wrong').hidden = false;
  };
  document.getElementById('host').attachShadow({mode:'open'}).innerHTML = '<button id="more"><span>More</span></button>';
</script>`

func TestCheckHitInChrome(t *testing.T) {
	if testing.Short() {
		t.Skip("drives a browser")
	}
	l := New(Config{LibraryDir: t.TempDir(), Offline: true, Texts: Texts{Tag: "test-hit"}})
	defer l.StopWatching()
	bin := l.findChrome()
	if bin == "" {
		t.Skip("no browser on this machine")
	}
	b, err := l.launchBrowser(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer b.close()
	send := func(method string, args map[string]any, session string) map[string]any {
		t.Helper()
		res, err := b.cdp.send(method, args, session)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	tab := send("Target.createTarget", map[string]any{"url": "about:blank"}, "")
	at := send("Target.attachToTarget", map[string]any{"targetId": tab["targetId"], "flatten": true}, "")
	session := at["sessionId"].(string)
	for _, domain := range []string{"Page", "Runtime", "Network", "DOM"} {
		send(domain+".enable", nil, session)
	}
	url := "data:text/html;base64," + base64.StdEncoding.EncodeToString([]byte(hitBoard))
	for _, tc := range []struct {
		name         string
		view         shotView
		clicks       bool
		want, events string
	}{
		{"phone", shotView{390, 844, true}, true, statusError, "tab:touch,more:touch"},
		{"desktop", shotView{1440, 900, false}, true, statusOK, "next:mouse,tab:mouse,more:mouse"},
		{"gallery", shotView{390, 844, true}, false, statusOK, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := shoot(b.cdp, session, url, tc.view, filepath.Join(t.TempDir(), "shot.jpg"), tc.clicks)
			if !got.Saved || !got.Loaded || got.Status != tc.want {
				t.Errorf("shot = %+v", got)
			}
			if tc.want == statusError {
				mustContain(t, "phone errors", strings.Join(got.Errors, "|"), "клик «Далее»: элемент перекрыт", "клик «Seats»: вкладка не показала")
				if len(got.Errors) != 2 {
					t.Errorf("unexpected errors: %v", got.Errors)
				}
			}
			r := send("Runtime.evaluate", map[string]any{"expression": "log.join(',')", "returnByValue": true}, session)
			if got := r["result"].(map[string]any)["value"]; got != tc.events {
				t.Errorf("trusted events = %v, want %q", got, tc.events)
			}
		})
	}
}

// Exercise input selection and reporting even on machines without a browser.
type hitPipe struct {
	failRestore bool
	pipe        *cdpPipe
	events      []string
}

func (h *hitPipe) Close() error { return nil }

func (h *hitPipe) Write(raw []byte) (int, error) {
	var req struct {
		ID     int
		Method string
		Params struct {
			Expression, Type string
			URLs             []string
		}
	}
	if err := json.Unmarshal(raw[:len(raw)-1], &req); err != nil {
		return 0, err
	}
	var value any
	switch req.Method {
	case "Network.setBlockedURLs":
		if h.failRestore && len(req.Params.URLs) == 0 {
			payload, _ := json.Marshal(map[string]any{"id": req.ID, "error": map[string]string{"message": "restore rejected"}})
			go h.pipe.onMessage(payload)
			return len(raw), nil
		}
		h.events = append(h.events, "block:"+strings.Join(req.Params.URLs, ","))
	case "Runtime.evaluate":
		switch expr := req.Params.Expression; {
		case strings.HasPrefix(expr, clickPrepare):
			value = []any{
				map[string]any{"label": "Pay", "blocked": true},
				map[string]any{"label": "Delete", "safe": false},
				map[string]any{"label": "Next", "safe": true},
			}
		case strings.Contains(expr, ".aim("):
			h.events = append(h.events, expr)
			value = map[string]int{"x": 42, "y": 20}
		case strings.Contains(expr, ".finish()"):
			value = "missed"
		}
	default:
		h.events = append(h.events, req.Method+"."+req.Params.Type)
	}
	out, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"result": map[string]any{"value": value}}})
	go h.pipe.onMessage(out)
	return len(raw), nil
}

func TestCheckHitInput(t *testing.T) {
	for _, mobile := range []bool{false, true} {
		h := &hitPipe{}
		h.pipe = &cdpPipe{in: h, pending: map[int]pendingCall{}}
		errs := &shotErrors{}
		clickThrough(h.pipe, "s", mobile, errs)
		want := "Input.dispatchMouseEvent.mousePressed,Input.dispatchMouseEvent.mouseReleased"
		if mobile {
			want = "Input.dispatchTouchEvent.touchStart,Input.dispatchTouchEvent.touchEnd"
		}
		if got := strings.Join(h.events, ","); got != "block:*,window.__tkCheck.aim(2),"+want+",block:" {
			t.Errorf("mobile=%v: events %s", mobile, got)
		}
		mustContain(t, "errors", strings.Join(errs.list(), "|"), "клик «Pay»: элемент перекрыт", "клик «Next»: нажатие не дошло")
	}
}

func TestCheckHitReportsBlockedRequestCleanupFailure(t *testing.T) {
	h := &hitPipe{failRestore: true}
	h.pipe = &cdpPipe{in: h, pending: map[int]pendingCall{}}
	errs := &shotErrors{}
	clickThrough(h.pipe, "s", false, errs)
	mustContain(t, "cleanup diagnostics", strings.Join(errs.list(), "|"), "restore rejected")
}
