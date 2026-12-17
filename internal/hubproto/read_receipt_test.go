package hubproto

import "testing"

func TestConnectorReadReceiptIsAnOpaqueHubReference(t *testing.T) {
	const id = "ev_0123456789abcdef01234567"
	if got := ReadReceiptID([]byte(`{"evidence":"` + id + `"}`)); got != id {
		t.Fatal(got)
	}
	for _, invalid := range []string{
		"", `{}`, `{"evidence":"42:5"}`, `{"evidence":"ev_123"}`,
		`{"evidence":"ev_notahash_notahash_notahash"}`,
		`{"text":"` + id + `"}`, `{"evidence":"` + id + `"} bad`,
	} {
		if got := ReadReceiptID([]byte(invalid)); got != "" {
			t.Fatalf("unexpected receipt %q", got)
		}
	}
}
