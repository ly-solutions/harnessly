package extproviders

import "testing"

func TestCleanProxy(t *testing.T) {
	for in, want := range map[string]string{
		"":                            "",
		" http://proxy.example:3128 ": "http://proxy.example:3128",
		"socks5://u:p@10.0.0.1:1080/": "socks5://u:p@10.0.0.1:1080",
		"https://proxy.example":       "https://proxy.example",
	} {
		got, err := CleanProxy(in)
		if err != nil || got != want {
			t.Fatalf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"proxy.example:3128", "ftp://proxy.example", "http://", "http://proxy.example/path", "http://proxy.example?x=1"} {
		if _, err := CleanProxy(bad); ReasonOf(err) != ReasonBadProxy {
			t.Fatalf("%q taken: %v", bad, err)
		}
	}
	if got := ShownProxy("http://user:secret@proxy.example:3128"); got != "http://user:%2A%2A%2A@proxy.example:3128" && got != "http://user:***@proxy.example:3128" {
		t.Fatalf("password shown: %q", got)
	}
	if env := ProxyEnv("http://p:1"); env["HTTPS_PROXY"] != "http://p:1" || env["NO_PROXY"] == "" {
		t.Fatalf("%v", env)
	}
}

func TestAccountProxyIsKeptChangedAndNotShownWithItsPassword(t *testing.T) {
	s, _ := newService(t)
	made, err := s.Create(Input{Name: "Work", BaseURL: "https://llm.example.ru", API: APIAnthropic, Key: "sk-work-1", Proxy: "http://u:secret@proxy.example:3128"})
	if err != nil {
		t.Fatal(err)
	}
	if made.Proxy == "" || made.Proxy == "http://u:secret@proxy.example:3128" {
		t.Fatalf("view: %q", made.Proxy)
	}
	// The page sends back what it was shown: the saved password stays.
	shown := made.Proxy
	if _, err := s.Update(made.ID, Patch{Proxy: &shown}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(made.ID); p.Proxy != "http://u:secret@proxy.example:3128" {
		t.Fatalf("kept: %q", p.Proxy)
	}
	bad := "ftp://x"
	if _, err := s.Update(made.ID, Patch{Proxy: &bad}); ReasonOf(err) != ReasonBadProxy {
		t.Fatal(err)
	}
	none := ""
	if _, err := s.Update(made.ID, Patch{Proxy: &none}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Get(made.ID); p.Proxy != "" {
		t.Fatalf("not removed: %q", p.Proxy)
	}
	// Several accounts of one address, each its own token and proxy.
	other, err := s.Create(Input{Name: "Home", BaseURL: "https://llm.example.ru", API: APIAnthropic, Key: "sk-home-2", Proxy: "socks5://10.0.0.2:1080"})
	if err != nil || other.ID == made.ID || other.Proxy != "socks5://10.0.0.2:1080" {
		t.Fatalf("%+v %v", other, err)
	}
}
