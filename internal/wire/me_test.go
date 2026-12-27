package wire_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

func meCall(t *testing.T, srv *wire.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// GET /api/v2/me and PATCH /api/v2/me/settings (spec §5) of a runtime on its own: defaults at revision 1, a patch at the
// current revision applied and kept in the file, another revision refused as a conflict, a setting out of its type
// refused whole, and no store means no such page.
func TestMeOfARuntimeOnItsOwn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	srv := &wire.Server{Me: &wire.FileMe{Path: file, Name: "Ada"}}

	code, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	if code != 200 || me["rev"] != float64(1) || me["email"] != nil || me["name"] != "Ada" || settings["uiVersion"] != "next" ||
		settings["density"] != "compact" || settings["defaultMachine"] != nil || len(settings["keys"].(map[string]any)) != 0 {
		t.Fatalf("me: %d %v", code, me)
	}

	code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":1,"patch":{"density":"compact","enterSends":false,"sendImmediately":true,"defaultMachine":"local","keys":{"deck.next":["Alt+KeyN"],"global.help":[]}}}`)
	got, _ := res["me"].(map[string]any)
	if code != 200 || res["r"] != "accepted" || got["rev"] != float64(2) {
		t.Fatalf("patch: %d %v", code, res)
	}
	_, me = meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ = me["settings"].(map[string]any)
	keys, _ := settings["keys"].(map[string]any)
	if settings["density"] != "compact" || settings["sendImmediately"] != true || settings["enterSends"] != false || settings["defaultMachine"] != "local" || settings["locale"] != "ru" ||
		len(keys) != 2 || len(keys["global.help"].([]any)) != 0 {
		t.Fatalf("after the patch: %v", me)
	}
	// Kept in the file: another Server on it reads the same.
	other := &wire.Server{Me: &wire.FileMe{Path: file}}
	if _, again := meCall(t, other, "GET", "/api/v2/me", ""); again["rev"] != float64(2) {
		t.Fatalf("a restart forgot the settings: %v", again)
	}

	if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":1,"patch":{"density":"full"}}`); code != http.StatusConflict || res["code"] != "conflict" {
		t.Fatalf("a stale revision: %d %v", code, res)
	}
	for _, bad := range []string{
		`{"rev":2,"patch":{"density":"huge"}}`, `{"rev":2,"patch":{"nope":1}}`, `{"rev":2,"patch":{"quickPrompts":[""]}}`,
		`{"rev":2,"patch":{"defaultMachine":"a b/c"}}`, `{"rev":2,"patch":{"keys":{"deck/next":["KeyN"]}}}`,
		`{"rev":2,"patch":{"keys":{"deck.next":["Alt KeyN"]}}}`, `{"rev":2,"patch":{"keys":{"deck.next":null}}}`, `{"rev":2,"patch":{"keys":null}}`, `{"rev":2,"patch":[]}`, `{"patch":{}}`, `{"rev":2}`, `nonsense`,
	} {
		if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", bad); code != http.StatusBadRequest || res["code"] != "bad-request" {
			t.Fatalf("%s: %d %v", bad, code, res)
		}
	}
	if _, me := meCall(t, srv, "GET", "/api/v2/me", ""); me["rev"] != float64(2) {
		t.Fatalf("a refused patch changed the revision: %v", me)
	}
	if code, _ := meCall(t, srv, "POST", "/api/v2/me", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /me: %d", code)
	}

	none := &wire.Server{}
	if code, res := meCall(t, none, "GET", "/api/v2/me", ""); code != http.StatusNotFound || res["code"] != "not-found" {
		t.Fatalf("no store: %d %v", code, res)
	}
}

// The dictation's settings: a model and the person's words, replaced whole; an unknown model or a bad word refuses the patch.
func TestMeVoiceSettings(t *testing.T) {
	srv := &wire.Server{Me: &wire.FileMe{Path: filepath.Join(t.TempDir(), "v2", "me.json")}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	voice, _ := me["settings"].(map[string]any)["voice"].(map[string]any)
	if voice["engine"] != "local" || len(voice["words"].([]any)) != 0 {
		t.Fatalf("default voice: %v", voice)
	}
	good := `{"rev":1,"patch":{"voice":{"engine":"openai","words":[{"word":"Sinopia","heard":["синопия"]},{"word":"harnessly","heard":[]}]}}}`
	if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", good); code != 200 || res["r"] != "accepted" {
		t.Fatalf("voice patch: %d %v", code, res)
	}
	_, me = meCall(t, srv, "GET", "/api/v2/me", "")
	voice, _ = me["settings"].(map[string]any)["voice"].(map[string]any)
	if voice["engine"] != "openai" || len(voice["words"].([]any)) != 2 {
		t.Fatalf("saved voice: %v", voice)
	}
	// Every model Settings offers can be picked: the page's list and this one must not part.
	for i, engine := range []string{"local", "chatgpt", "openai", "yandex"} {
		pick := fmt.Sprintf(`{"rev":%d,"patch":{"voice":{"engine":%q,"words":[]}}}`, 2+i, engine)
		if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", pick); code != 200 || res["r"] != "accepted" {
			t.Fatalf("pick %s: %d %v", engine, code, res)
		}
	}
	// Words while speaking on the ChatGPT plan: only a person's own yes turns them on.
	if _, me = meCall(t, srv, "GET", "/api/v2/me", ""); strings.Contains(fmt.Sprint(me), "live") {
		t.Fatalf("live without a yes: %v", me)
	}
	// Both answers are kept: a no is not the same as never having been asked.
	for i, live := range []bool{true, false} {
		patch := fmt.Sprintf(`{"rev":%d,"patch":{"voice":{"engine":"chatgpt","words":[],"live":%v}}}`, 6+i, live)
		if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", patch); code != 200 || res["r"] != "accepted" {
			t.Fatalf("live %v: %d %v", live, code, res)
		}
		_, me = meCall(t, srv, "GET", "/api/v2/me", "")
		if voice, _ = me["settings"].(map[string]any)["voice"].(map[string]any); voice["live"] != live {
			t.Fatalf("saved live %v: %v", live, voice)
		}
	}
	for _, bad := range []string{
		`{"rev":8,"patch":{"voice":{"engine":"whisper","words":[]}}}`,
		`{"rev":8,"patch":{"voice":{"engine":"local","words":[{"word":"","heard":[]}]}}}`,
		`{"rev":8,"patch":{"voice":{"engine":"local","words":[{"word":"a","heard":[""]}]}}}`,
		`{"rev":8,"patch":{"voice":{"engine":"local"}}}`,
		`{"rev":8,"patch":{"voice":{"engine":"local","words":[],"extra":1}}}`,
	} {
		if code, res := meCall(t, srv, "PATCH", "/api/v2/me/settings", bad); code != http.StatusBadRequest || res["code"] != "bad-request" {
			t.Fatalf("%s: %d %v", bad, code, res)
		}
	}
}

// The hour the day starts at: 3 (Moscow) by default and for a record written before it, 0–23 taken, else refused.
func TestMeDayStartHour(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	if settings["dayStartHour"] != float64(3) || settings["locale"] != "en" || me["rev"] != float64(4) {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{`24`, `-1`, `"5"`, `2.5`} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"dayStartHour":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"dayStartHour":0}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	if code != 200 || settings["dayStartHour"] != float64(0) {
		t.Fatalf("patch: %d %v", code, me)
	}
}

// The menu's layout: empty lists by default and for a record written before it, keys of the menu taken, else refused.
func TestMeNav(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	nav, _ := settings["nav"].(map[string]any)
	if order, ok := nav["order"].([]any); !ok || len(order) != 0 {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{`{"order":null,"hidden":[],"apps":[]}`, `{"order":["a b"],"hidden":[],"apps":[]}`, `{"order":[],"hidden":[],"apps":[],"x":1}`, `[]`} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"nav":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"nav":{"order":["newChat","app:harnessly.boards","apps"],"hidden":["search"],"apps":["harnessly.docs"]}}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	nav, _ = settings["nav"].(map[string]any)
	if order, _ := nav["order"].([]any); code != 200 || len(order) != 3 || order[1] != "app:harnessly.boards" {
		t.Fatalf("patch: %d %v", code, me)
	}
}

// The browser-kept choices: empty and not synced for an older record; a known key taken, an unknown one or a missing
// map refused.
func TestMePrefs(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	prefs, _ := settings["prefs"].(map[string]any)
	if values, ok := prefs["values"].(map[string]any); !ok || len(values) != 0 || prefs["synced"] != false {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{`{"synced":true,"values":null}`, `{"synced":true,"values":{"evil":"1"}}`, `{"synced":true,"values":{},"x":1}`, `[]`} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"prefs":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"prefs":{"synced":true,"values":{"hl-theme":"dark","voice.lang":"en","hx.picker.quick":"[\"claude:opus\"]","hl:pane-sites":"{\"added\":[\"docs.example\"],\"removed\":[]}"}}}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	prefs, _ = settings["prefs"].(map[string]any)
	if values, _ := prefs["values"].(map[string]any); code != 200 || prefs["synced"] != true || values["hl-theme"] != "dark" {
		t.Fatalf("patch: %d %v", code, me)
	}
}

// The notices' colour: contrast by default and for a record written before it, contrast or theme taken, else refused.
func TestMeNoticeColor(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	if settings["noticeColor"] != "contrast" {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{`"dark"`, `""`, `1`} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"noticeColor":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"noticeColor":"theme"}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	if code != 200 || settings["noticeColor"] != "theme" {
		t.Fatalf("patch: %d %v", code, me)
	}
	var st wire.PersonSettings
	wire.NormalizeSettings(&st)
	if st.NoticeColor != wire.NoticeColorContrast {
		t.Fatalf("normalized: %q", st.NoticeColor)
	}
}

// Weekly and monthly limit reset schedule: Monday 03:00 and the 1st at 03:00 by default and for an older record,
// valid values taken, out-of-range days or malformed times refused.
func TestMeLimitReset(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	lr, _ := settings["limitReset"].(map[string]any)
	if lr["weekDay"] != float64(0) || lr["weekTime"] != "03:00" || lr["monthDay"] != float64(1) || lr["monthTime"] != "03:00" {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{
		`{"weekDay":7,"weekTime":"03:00","monthDay":1,"monthTime":"03:00"}`,
		`{"weekDay":0,"weekTime":"25:00","monthDay":1,"monthTime":"03:00"}`,
		`{"weekDay":0,"weekTime":"03:00","monthDay":0,"monthTime":"03:00"}`,
		`{"weekDay":0,"weekTime":"03:00","monthDay":32,"monthTime":"03:00"}`,
		`{"weekDay":0,"weekTime":"3:00","monthDay":1,"monthTime":"03:00"}`,
	} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"limitReset":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"limitReset":{"weekDay":4,"weekTime":"09:30","monthDay":15,"monthTime":"00:00"}}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	lr, _ = settings["limitReset"].(map[string]any)
	if code != 200 || lr["weekDay"] != float64(4) || lr["weekTime"] != "09:30" || lr["monthDay"] != float64(15) || lr["monthTime"] != "00:00" {
		t.Fatalf("patch: %d %v", code, me)
	}
}

// Provider accounts selection: empty map by default and for an older record, valid provider->account tokens taken, bad tokens refused.
func TestMeProviderAccounts(t *testing.T) {
	file := filepath.Join(t.TempDir(), "v2", "me.json")
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	_ = os.WriteFile(file, []byte(`{"settings":{"uiVersion":"next","locale":"en","textSize":"m","enterSends":true},"rev":4}`), 0o600)
	srv := &wire.Server{Me: &wire.FileMe{Path: file}}
	_, me := meCall(t, srv, "GET", "/api/v2/me", "")
	settings, _ := me["settings"].(map[string]any)
	pa, ok := settings["providerAccounts"].(map[string]any)
	if !ok || len(pa) != 0 {
		t.Fatalf("an older record: %v", me)
	}
	for _, bad := range []string{`null`, `{"":"m1"}`, `{"claude":"bad value"}`, `[]`} {
		if code, _ := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"providerAccounts":`+bad+`}}`); code == 200 {
			t.Fatalf("%s taken", bad)
		}
	}
	code, me := meCall(t, srv, "PATCH", "/api/v2/me/settings", `{"rev":4,"patch":{"providerAccounts":{"claude":"auto","codex":"m-1:personal"}}}`)
	settings, _ = me["me"].(map[string]any)["settings"].(map[string]any)
	pa, _ = settings["providerAccounts"].(map[string]any)
	if code != 200 || pa["claude"] != "auto" || pa["codex"] != "m-1:personal" {
		t.Fatalf("patch: %d %v", code, me)
	}
}

// An account with nothing to upgrade is marked at its first look, so an "ask" picked later stays an "ask".
func TestPermissionAskPickedLaterStays(t *testing.T) {
	st := wire.DefaultSettings()
	st.Prefs.Synced = true
	wire.NormalizeSettings(&st)
	st.Prefs.Values["hx-next-new-chat-choice"] = `{"provider":"claude","model":"opus","permission":"ask"}`
	wire.NormalizeSettings(&st)
	if got := st.Prefs.Values["hx-next-new-chat-choice"]; !strings.Contains(got, `"permission":"ask"`) {
		t.Fatalf("an explicit ask became %s", got)
	}
}

func TestPermissionDefaultMigration(t *testing.T) {
	st := wire.DefaultSettings()
	st.Prefs.Values["hx-next-new-chat-choice"] = `{"provider":"claude","model":"opus","permission":"ask"}`
	wire.NormalizeSettings(&st)
	if st.Prefs.Values["hx-perm-bypass-v1"] != "1" {
		t.Fatal("expected hx-perm-bypass-v1 marker to be set")
	}
	if !strings.Contains(st.Prefs.Values["hx-next-new-chat-choice"], `"permission":"bypass"`) {
		t.Fatalf("expected ask to migrate to bypass, got %s", st.Prefs.Values["hx-next-new-chat-choice"])
	}
	// After migration, an explicit choice of "ask" is preserved.
	st.Prefs.Values["hx-next-new-chat-choice"] = `{"provider":"claude","model":"opus","permission":"ask"}`
	wire.NormalizeSettings(&st)
	if !strings.Contains(st.Prefs.Values["hx-next-new-chat-choice"], `"permission":"ask"`) {
		t.Fatalf("expected explicit ask after migration to stay, got %s", st.Prefs.Values["hx-next-new-chat-choice"])
	}
}
