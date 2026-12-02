package connections

import (
	"errors"
	"testing"
)

func TestSelectDeploymentTrackerDefault(t *testing.T) {
	s := New(t.TempDir(), newPerson(), nil,
		EnvConn{
			Conn: Conn{
				ID:           "env-tracker",
				Kind:         "youtrack",
				Name:         "tracker.example.test",
				BaseURL:      "https://tracker.example.test",
				Capabilities: []Capability{Issues},
			},
			Cred: func() Credentials { return Credentials{FieldToken: "t1"} },
		},
		EnvConn{
			Conn: Conn{
				ID:           "env-gitlab",
				Kind:         "gitlab",
				Name:         "gitlab.example.test",
				BaseURL:      "https://gitlab.example.test",
				Capabilities: []Capability{Issues, Code},
			},
			Cred: func() Credentials { return Credentials{FieldToken: "t2"} },
		},
	)

	// Deployment tracker wins over deployment code host when neither is marked primary.
	got, choices, err := s.Select(Issues, "")
	if err != nil || len(choices) != 0 || got.ID != "env-tracker" {
		t.Fatalf("Select(Issues) = (%q, %d choices, %v), want env-tracker", got.ID, len(choices), err)
	}

	// Code capability still picks env-gitlab cleanly.
	got, choices, err = s.Select(Code, "")
	if err != nil || len(choices) != 0 || got.ID != "env-gitlab" {
		t.Fatalf("Select(Code) = (%q, %d choices, %v), want env-gitlab", got.ID, len(choices), err)
	}

	// Explicit primary on env-gitlab overrides the deployment default.
	if _, err := s.SetPrimary("env-gitlab"); err != nil {
		t.Fatalf("SetPrimary: %v", err)
	}
	got, choices, err = s.Select(Issues, "")
	if err != nil || len(choices) != 0 || got.ID != "env-gitlab" {
		t.Fatalf("Select(Issues) after SetPrimary = (%q, %d choices, %v), want env-gitlab", got.ID, len(choices), err)
	}

	// Two deployment trackers without a primary remain ambiguous.
	s2 := New(t.TempDir(), newPerson(), nil,
		EnvConn{
			Conn: Conn{ID: "env-tracker-1", Kind: "youtrack", Capabilities: []Capability{Issues}},
			Cred: func() Credentials { return Credentials{FieldToken: "t1"} },
		},
		EnvConn{
			Conn: Conn{ID: "env-tracker-2", Kind: "jira", Capabilities: []Capability{Issues}},
			Cred: func() Credentials { return Credentials{FieldToken: "t2"} },
		},
	)
	_, choices, err = s2.Select(Issues, "")
	if !errors.Is(err, ErrAccountRequired) || len(choices) != 2 {
		t.Fatalf("two deployment trackers = (%d choices, %v), want ErrAccountRequired", len(choices), err)
	}
}
