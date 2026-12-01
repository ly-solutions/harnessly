package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
)

func TestConnectionRoutesSelectExactAccount(t *testing.T) {
	t.Setenv("RUNTIME_WEB_FEATURES", "unified-connections")
	call, d := connRig(t, nil)
	const cli = "/api/cli/connections"
	base := platformAPI + "/connections"
	if status, reply := call(http.MethodGet, cli, "", connCLI); status != 200 || reply["accountSelection"] != true {
		t.Fatalf("selection support: %d %v", status, reply)
	}
	selectIssues := cli + "/select?capability=issues"
	if status, reply := call(http.MethodGet, selectIssues, "", connCLI); status != 404 || reply["error"] != "not-found" {
		t.Fatalf("no account: %d %v", status, reply)
	}

	connect := func(token, name string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]any{
			"detection": json.RawMessage(`{"kind":"fake-tracker","baseUrl":"https://fake.test","deployment":"cloud","methods":[{"id":"pat","fields":[{"id":"token","secret":true}]}],"capabilities":["issues","pages"]}`),
			"method":    "pat", "credentials": map[string]string{"token": token}, "name": name,
		})
		if err != nil {
			t.Fatal(err)
		}
		status, reply := call(http.MethodPost, base, string(payload), connPage)
		if status != 200 {
			t.Fatalf("connect: %d %v", status, reply)
		}
		return reply["connection"].(map[string]any)["id"].(string)
	}
	checkID := func(path, id string) {
		t.Helper()
		if status, reply := call(http.MethodGet, path, "", connCLI); status != 200 || reply["connection"].(map[string]any)["id"] != id {
			t.Fatalf("want account %s: %d %v", id, status, reply)
		}
	}
	personal := connect(connFakeToken, "Personal")
	checkID(selectIssues, personal)
	work := connect(connFakeToken+"-other", "Work")
	if work == personal {
		t.Fatal("connecting a second subject replaced the first")
	}
	if status, reply := call(http.MethodGet, selectIssues, "", connCLI); status != 409 || reply["error"] != "account-required" || len(reply["choices"].([]any)) != 2 {
		t.Fatalf("ambiguity: %d %v", status, reply)
	}
	checkID(selectIssues+"&connection="+work, work)
	if status, reply := call(http.MethodGet, cli+"/select?capability=code&connection="+work, "", connCLI); status != 400 || reply["error"] != "unsupported" {
		t.Fatalf("wrong capability: %d %v", status, reply)
	}

	if status, reply := call(http.MethodPatch, base+"/"+work, `{"primary":true}`, connPage); status != 200 {
		t.Fatalf("make primary: %d %v", status, reply)
	}
	// Missing sign-in material does not turn the other account into the default.
	if err := safeFor(d).store.Remove("conn-" + work); err != nil {
		t.Fatal(err)
	}
	checkID(selectIssues, work)
	link := cli + "/resolve?url=" + url.QueryEscape("https://fake.test/browse/FK-1")
	if status, reply := call(http.MethodGet, link, "", connCLI); status != 424 || reply["error"] != "denied" || reply["connection"].(map[string]any)["id"] != work {
		t.Fatalf("the selected account should be denied: %d %v", status, reply)
	}
	checkID(link+"&connection="+personal, personal)
	if status, reply := call(http.MethodGet, link+"&connection=does-not-exist", "", connCLI); status != 404 || reply["error"] != "not-found" {
		t.Fatalf("unknown account must not fall through: %d %v", status, reply)
	}
}
