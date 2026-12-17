package connect

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInstallCommands(t *testing.T) {
	u, w := InstallCommands("https://h.example.com/", "hx_abcdefghijklmnopqrstuvwx")
	if u != "curl -fsSL https://h.example.com/connect/install/hx_abcdefghijklmnopqrstuvwx | sh" ||
		w != "irm https://h.example.com/connect/install/hx_abcdefghijklmnopqrstuvwx.ps1 | iex" {
		t.Fatalf("%q %q", u, w)
	}
	for _, bad := range []string{"", "https://h.example.com/'; rm -rf ~", "ftp://x", "https://a b"} {
		if u, _ := InstallCommands(bad, "hx_abcdefghijklmnopqrstuvwx"); u != "" {
			t.Fatalf("%q gave %q", bad, u)
		}
	}
}

func TestPublicBase(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("GET", "http://127.0.0.1:8022/x", nil)
	if b := s.PublicBase(r); b != "" {
		t.Fatalf("loopback: %q", b)
	}
	r = httptest.NewRequest("GET", "http://127.0.0.1:8022/x", nil)
	r.Header.Set("X-Forwarded-Host", "harnessly.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	if b := s.PublicBase(r); b != "https://harnessly.example.com" {
		t.Fatalf("proxied: %q", b)
	}
	s.URL = "https://set.example.com/"
	if b := s.PublicBase(r); b != "https://set.example.com" {
		t.Fatalf("set: %q", b)
	}
}

func TestInstallScriptRefusesBadCode(t *testing.T) {
	s := &Server{Dir: t.TempDir(), URL: "https://h.example.com", Download: "https://dl.example.com"}
	for _, p := range []string{"/connect/install/hx_aaaaaaaaaaaaaaaaaaaaaaaa", "/connect/install/x';id;'.ps1"} {
		rec := httptest.NewRecorder()
		s.ServeInstall(rec, httptest.NewRequest("GET", p, nil))
		if !strings.Contains(rec.Body.String(), "код") || strings.Contains(rec.Body.String(), "curl") {
			t.Fatalf("%s: %s", p, rec.Body.String())
		}
	}
	code, _ := s.IssueCode()
	rec := httptest.NewRecorder()
	s.ServeInstall(rec, httptest.NewRequest("GET", "/connect/install/"+code+".ps1", nil))
	if b := rec.Body.String(); !strings.Contains(b, "$CODE = '"+code+"'") || !strings.Contains(b, "$DL = 'https://dl.example.com'") {
		t.Fatalf("ps1: %s", b)
	}
}

func TestTagNewer(t *testing.T) {
	for _, pair := range [][2]string{{"10", "9"}, {"1.10", "1.09"}, {"1.0.1", "1"}, {"100000000000000000000", "99999999999999999999"}} {
		a, b := "connect-v"+pair[0], "connect-v"+pair[1]
		if !tagNewer(a, b) || tagNewer(b, a) {
			t.Errorf("expected %s after %s", a, b)
		}
	}
	if tagNewer("connect-v1.00", "connect-v1") {
		t.Error("trailing zero changed version")
	}
}
