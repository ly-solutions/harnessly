package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hlcli"
	"github.com/ly-solutions/harnessly/internal/mediagen"
	"github.com/ly-solutions/harnessly/internal/wire"
)

type mediaFixtureAccount struct{ p extproviders.Provider }

func (m mediaFixtureAccount) List() ([]extproviders.View, error) {
	p := m.p
	return []extproviders.View{{ID: p.ID, Name: p.Name, API: p.API, BaseURL: p.BaseURL, HasKey: true, Models: p.Models, Proxied: p.Proxied()}}, nil
}
func (m mediaFixtureAccount) Get(id string) (extproviders.Provider, error) {
	if id != m.p.ID {
		return extproviders.Provider{}, os.ErrNotExist
	}
	return m.p, nil
}
func (m mediaFixtureAccount) Key(extproviders.Provider) (string, error) { return "local-fixture", nil }

func TestMediaCLIThroughScopedRuntime(t *testing.T) {
	const id = "qwen-audio-3.0-asr-flash"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-fixture" || r.URL.Path != "/custom/api/v1/services/aigc/multimodal-generation/generation" {
			t.Errorf("wrong provider route %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"output":{"text":"First.\nSecond."}}`)
	}))
	defer upstream.Close()
	p := extproviders.Provider{ID: "studio", Name: "Studio", BaseURL: upstream.URL + "/custom/compatible-mode/v1", API: extproviders.APIOpenAI, Models: []extproviders.Model{{ID: id}}}
	const chat = "own-conversation"
	data, workspace := t.TempDir(), t.TempDir()
	cli := &gate.CLIToken{DataDir: data, Headers: []string{"x-cli-token"}}
	d := deps{DataDir: data, Home: t.TempDir(), WorkspaceRoot: workspace, CLI: cli}
	const launch = "abcd1234abcd1234"
	grantDir := filepath.Join(data, "app-launch", launch)
	if err := os.MkdirAll(grantDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(grantDir, "grant.json"), []byte(`{"apps":[],"conversation":"own-conversation"}`), 0600); err != nil {
		t.Fatal(err)
	}
	token, err := cli.IssueAgent(launch, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	service := &mediagen.Service{Dir: mediaDir(d), Registry: mediaFixtureAccount{p}, AllowHTTP: true}
	uploads := wire.Uploads{Dir: filepath.Join(data, "v2", "uploads"), Limits: wire.DefaultLimits}
	storeUpload := func(name string) (string, string) {
		t.Helper()
		ref, code := uploads.Put(name, "audio/wav", -1, strings.NewReader("synthetic recorded speech"))
		if code != "" {
			t.Fatal(code)
		}
		_, file, ok := uploads.Get(ref.ID)
		if !ok {
			t.Fatal("upload not saved")
		}
		return ref.ID, file
	}
	own, recording := storeUpload("example.wav")
	_, otherRecording := storeUpload("other.wav")
	project := filepath.Join(workspace, "audio")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	d.MediaChat = func(_ context.Context, id, upload string) (string, bool) {
		if id != chat {
			return "", false
		}
		return project, upload == own
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveMediaCLI(d, service, w, r) }))
	defer server.Close()
	run := func(args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		code := hlcli.Run(args, hlcli.Env{Getenv: func(k string) string {
			switch k {
			case "HARNESSLY_URL":
				return server.URL
			case "HARNESSLY_CLI_TOKEN":
				return token
			}
			return ""
		}, Stdout: &out, Stderr: &errs})
		if code != 0 {
			t.Fatalf("CLI %s: %s", args, errs.String())
		}
		return out.String()
	}
	raw := run("media", "models", "--json")
	var catalog struct {
		Models []struct{ Provider, Model, ProfileID, ChatModel string }
	}
	if err := json.Unmarshal([]byte(raw), &catalog); err != nil || len(catalog.Models) != 1 {
		t.Fatalf("catalog: %s", raw)
	}
	model := catalog.Models[0]
	if model.Provider != p.ID || model.Model != id || model.ProfileID != extProfileID(p.ID) || model.ChatModel != extAlias(p.ID, id) {
		t.Fatalf("picker routing: %+v", model)
	}
	raw = run("media", "transcribe", "--provider", p.ID, "--model", id, "--input", recording, "--json")
	var result mediagen.Snapshot
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.Conv != "own-conversation" || result.Text != "First.\nSecond." || len(result.Files) != 1 {
		t.Fatalf("job: %s", raw)
	}
	stored, err := os.ReadFile(result.Files[0].Path)
	if err != nil || string(stored) != result.Text {
		t.Fatalf("transcript file = %s (%v)", stored, err)
	}
	other := httptest.NewRecorder()
	serveMediaFor(service, mediaInputs(d, service, "other-conversation").read, other, httptest.NewRequest(http.MethodGet, "/api/cli/media?id="+result.ID, nil), "other-conversation")
	if other.Code != http.StatusNotFound || strings.Contains(other.Body.String(), result.Text) {
		t.Fatal("the second conversation received this job")
	}
	scoped := mediaInputs(d, service, chat)
	if !scoped.read(result.Files[0].Path) || scoped.read(otherRecording) || mediaInputs(d, service, "other-conversation").read(result.Files[0].Path) {
		t.Fatal("wrong attachment or artifact scope")
	}
	file := filepath.Join(project, "input.wav")
	if err := os.WriteFile(file, []byte("my file"), 0600); err != nil {
		t.Fatal(err)
	}
	if !scoped.read(file) || !scoped.write(project) || scoped.write(workspace) {
		t.Fatal("wrong project scope")
	}

}
