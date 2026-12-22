package docsreader

import "testing"

func TestAddress(t *testing.T) {
	for in, want := range map[string]string{
		"":                          "",
		"https://hub.example.com":   "https://hub.example.com/agents/docs/",
		"https://hub.example.com/":  "https://hub.example.com/agents/docs/",
		"https://example.com/hub/":  "https://example.com/hub/agents/docs/",
		"http://hub.example.com:81": "http://hub.example.com:81/agents/docs/",
	} {
		if got := Address(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestReaderKnowsItsOwnAddressesOnly(t *testing.T) {
	for _, c := range []struct{ reader, address, slug string }{
		{"https://hub.example.com/agents/docs/", "https://hub.example.com/agents/docs/plan-x1", "plan-x1"},
		{"https://hub.example.com/agents/docs/", "https://HUB.example.com:443/agents/docs/plan-x1/?v=2", "plan-x1"},
		{"https://hub.example.com/agents/docs/", "https://old.example.com/a/plan-x1", "plan-x1"},
		{"https://hub.example.com:8443/agents/docs/", "https://hub.example.com:8443/agents/docs/plan-x1", "plan-x1"},
		{"http://hub.example.com:8080/agents/docs/", "http://hub.example.com:8080/agents/docs/plan-x1", "plan-x1"},
		{"https://example.com/hub/agents/docs/", "https://example.com/hub/agents/docs/plan-x1", "plan-x1"},

		{"https://hub.example.com/agents/docs/", "http://hub.example.com/agents/docs/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://hub.example.com:8443/agents/docs/plan-x1", ""},
		{"https://hub.example.com:8443/agents/docs/", "https://hub.example.com/agents/docs/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://hub.example.com.evil.example/agents/docs/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://user@hub.example.com/agents/docs/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://hub.example.com/agents/chats/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://hub.example.com/agents/docs/", ""},
		{"https://hub.example.com/agents/docs/", "https://hub.example.com/agents/docs/a/b", ""},
		{"https://hub.example.com/agents/docs/", "http://old.example.com/a/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "https://old.example.com/b/plan-x1", ""},
		{"https://hub.example.com/agents/docs/", "plan-x1", ""},
		{"", "https://hub.example.com/agents/docs/plan-x1", ""},
	} {
		if got := Of(c.reader, "old.example.com").Slug(c.address); got != c.slug {
			t.Errorf("%s in %s: %q, want %q", c.address, c.reader, got, c.slug)
		}
	}
	for _, bad := range []string{"", "hub.example.com/agents/docs/", "ftp://hub.example.com/", "https://u:p@hub.example.com/", "https://hub.example.com/docs", "https://hub.example.com/docs/?x=1"} {
		if Of(bad).Set() {
			t.Errorf("%q is no reader", bad)
		}
	}
}

func TestFromEnv(t *testing.T) {
	for name, c := range map[string]struct {
		env  map[string]string
		url  string
		told bool
	}{
		"no hub":              {nil, "", false},
		"a hub that says":     {map[string]string{"RUNTIME_HUB_URL": "https://dial.example.com", EnvReader: "https://hub.example.com/agents/docs/"}, "https://hub.example.com/agents/docs/x", true},
		"an older hub":        {map[string]string{"RUNTIME_HUB_URL": "https://hub.example.com"}, "https://hub.example.com/agents/docs/x", false},
		"a hub without them":  {map[string]string{"RUNTIME_HUB_URL": "https://hub.example.com", EnvReader: None}, "", false},
		"only a link":         {map[string]string{EnvLinked: "https://hub.example.com"}, "https://hub.example.com/agents/docs/x", false},
		"only an observer":    {map[string]string{EnvLinked: Elsewhere}, "", false},
		"a broken word of it": {map[string]string{"RUNTIME_HUB_URL": "https://hub.example.com", EnvReader: "nonsense"}, "", false},
	} {
		r := FromEnv(func(k string) string { return c.env[k] })
		if r.URL("x") != c.url || r.Told() != c.told {
			t.Errorf("%s: %q told %v", name, r.URL("x"), r.Told())
		}
	}
}

func TestSlugAddress(t *testing.T) {
	const hub, reader = "https://hub.example.com", "https://hub.example.com/agents/docs/"
	for name, c := range map[string]struct {
		env  map[string]string
		want string
	}{
		"nothing":                 {nil, ""},
		"the hub's word":          {map[string]string{EnvReader: reader, "ARTIFACTS_URL": "https://docs.example.com"}, reader + "x-1"},
		"the service":             {map[string]string{EnvLinked: hub, "ARTIFACTS_URL": "https://docs.example.com/"}, "https://docs.example.com/a/x-1"},
		"the service, as the env": {map[string]string{EnvLinked: hub, "RUNTIME_ARTIFACTS_URL": "https://docs.example.com"}, "https://docs.example.com/a/x-1"},
		"its host":                {map[string]string{"RUNTIME_DOCS_HOST": "docs.example.com"}, "https://docs.example.com/a/x-1"},
		"no host at all":          {map[string]string{"RUNTIME_DOCS_HOST": "docs.example.com/x"}, ""},
		"an older hub":            {map[string]string{EnvLinked: hub}, reader + "x-1"},
		"an observer":             {map[string]string{EnvLinked: Elsewhere}, ""},
	} {
		if got := SlugAddress(func(k string) string { return c.env[k] }, "x-1"); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
