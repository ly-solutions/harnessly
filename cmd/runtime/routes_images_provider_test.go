package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/codexaccounts"
	"github.com/ly-solutions/harnessly/internal/imagegen"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/mediagen"
)

func TestImagesProviderValidation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		provider imagegen.Provider
		body     string
		want     string
	}{
		{"unknown", "", `{"prompt":"a bird","provider":"unknown"}`, "provider is codex, antigravity or higgsfield"},
		{"transparent", "", `{"prompt":"a bird","provider":"antigravity","transparent":true}`, "does not support transparent"},
		{"default", imagegen.Antigravity, `{"prompt":"a bird","transparent":true}`, "does not support transparent"},
		{"higgsfield not connected", "", `{"prompt":"a bird","provider":"higgsfield","model":"nano_banana_pro"}`, "Higgsfield is not connected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &imagegen.Service{Dir: t.TempDir(), DefaultProvider: tc.provider}
			r := httptest.NewRequest(http.MethodPost, "/api/platform/images", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			serveImages(s, &mediagen.Service{}, func(string) bool { return false }, w, r)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("response = %d %s", w.Code, w.Body.String())
			}
			if len(s.List("", "")) != 0 {
				t.Fatal("invalid provider request started a job")
			}
		})
	}
}

func TestImagesProvidersListsHiggsfieldOnlyWhenConnected(t *testing.T) {
	s := &imagegen.Service{Dir: t.TempDir()}
	r := httptest.NewRequest(http.MethodGet, "/api/platform/images?providers=1", nil)
	w := httptest.NewRecorder()
	serveImages(s, &mediagen.Service{}, func(string) bool { return false }, w, r)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `"codex"`) || !strings.Contains(body, `"antigravity"`) || strings.Contains(body, "higgsfield") {
		t.Fatalf("response = %d %s", w.Code, body)
	}
}

func TestImagesEstimateIsForAPaidProviderOnly(t *testing.T) {
	s := &imagegen.Service{Dir: t.TempDir()}
	r := httptest.NewRequest(http.MethodPost, "/api/platform/images?estimate=1", strings.NewReader(`{"provider":"codex","prompt":"x"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	serveImages(s, &mediagen.Service{}, func(string) bool { return false }, w, r)
	if w.Code != http.StatusBadRequest || len(s.List("", "")) != 0 {
		t.Fatalf("response = %d %s", w.Code, w.Body.String())
	}
}

func TestImagesProvidersOmitsCodexWhenNoAccountIsEligible(t *testing.T) {
	s := &imagegen.Service{
		Dir:           t.TempDir(),
		CodexAccounts: func() []imagegen.CodexAccount { return nil },
	}
	r := httptest.NewRequest(http.MethodGet, "/api/platform/images?providers=1", nil)
	w := httptest.NewRecorder()
	serveImages(s, &mediagen.Service{}, func(string) bool { return false }, w, r)
	body := w.Body.String()
	if w.Code != http.StatusOK || strings.Contains(body, `"codex"`) || !strings.Contains(body, `"antigravity"`) {
		t.Fatalf("response = %d %s", w.Code, body)
	}
}

func TestEligibleCodexAccountsSkipsRefusedAndPrefersMain(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	mainCodex := filepath.Join(home, ".codex")
	if err := os.MkdirAll(mainCodex, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mainCodex, "auth.json"), []byte(`{"tokens":{"access_token":"tok"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st := &codexaccounts.Store{Dir: dir, Main: mainCodex}
	personal, err := st.Add("Мой личный")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetMain(personal.ID); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.AuthFile(personal.ID), []byte(`{"tokens":{"access_token":"tok2"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	rejected, err := st.Add("Отказавший")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(st.AuthFile(rejected.ID), []byte(`{"tokens":{"access_token":"tok3"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	now := float64(time.Now().Unix())
	// Main ~/.codex is at 100% seven_day limit.
	rateCache := &limits.Cache{File: filepath.Join(dir, "rate-limits.json")}
	if _, err := rateCache.Write("codex", limits.Data{
		"ts":        now,
		"seven_day": limits.Data{"used_percentage": 100.0, "resets_at": now + 3600},
	}); err != nil {
		t.Fatal(err)
	}
	// Personal account has 75% used (healthy); rejected account has rejected auth error.
	profCache := profileCacheFor(dir)
	if err := profCache.Put(limits.Account{Profile: codexLoginProfileID(personal.ID)}, limits.Data{
		"ts":        now,
		"seven_day": limits.Data{"used_percentage": 75.0, "resets_at": now + 3600},
	}, now); err != nil {
		t.Fatal(err)
	}
	if err := profCache.Fail(limits.Account{Profile: codexLoginProfileID(rejected.ID)}, "the provider did not accept the key", false, now); err != nil {
		t.Fatal(err)
	}
	// Also mark rejected=true explicitly in case locale differs.
	if err := profCache.Put(limits.Account{Profile: codexLoginProfileID(rejected.ID)}, limits.Data{
		"ts":    now - 10,
		"error": limits.Data{"message": "refused", "at": now, "rejected": true},
	}, now); err != nil {
		t.Fatal(err)
	}

	prev := codexLoginStore.Swap(st)
	t.Cleanup(func() { codexLoginStore.Store(prev) })
	t.Setenv("CODEX_HOME", mainCodex)

	got := eligibleCodexAccounts(deps{DataDir: dir, Home: home})
	if len(got) != 1 || got[0].ID != codexLoginProfileID(personal.ID) || got[0].Home != st.Home(personal.ID) {
		t.Fatalf("got %+v, want only personal account %s", got, codexLoginProfileID(personal.ID))
	}
}
