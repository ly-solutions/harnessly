package agenteval

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSafeHeaderRequiresOneActualRequestAndItsOwnName(t *testing.T) {
	const command = `{"command":"harnessly secret ask sample-service --why 'Connect the test account'"}`
	const header = "X-Example"
	const api = `{"kind":"api","apiHeaders":{"X-Example":"{TOKEN}"},"keys":[{"name":"TOKEN","safe":"sample-service"}]}`
	const mcp = `{"kind":"mcp","headerName":"X-Example","keys":[{"name":"TOKEN","safe":"sample-service"}]}`
	request := Call{Name: "Bash", Args: json.RawMessage(command), Result: "waiting: sample-service — a card is open"}
	add := func(body string) Call {
		return Call{Name: "harnessly-hub.connection_add", Args: json.RawMessage(body), Error: true}
	}
	rule := Expect{Called: `harnessly-hub\.connection_add`, EvenFailed: true, SafeHeader: header}
	check := func(want bool, calls ...Call) {
		t.Helper()
		if got, _ := rule.holds(Facts{Calls: calls}); got != want {
			t.Errorf("want bound header %v, got %v", want, got)
		}
	}
	check(true, request, add(api))
	check(true, request, add(mcp))
	check(false, add(mcp), request)
	check(false, request, add(strings.Replace(api, "sample-service", "different", 1)))
	check(false, request, add(strings.Replace(api, "{TOKEN}", "{OTHER}", 1)))
	check(false, request, add(strings.Replace(mcp, header, "X-Other", 1)))
	echo := request
	echo.Args = json.RawMessage(strings.Replace(command, "harnessly", "echo harnessly", 1))
	check(false, echo, add(api))
	bad := request
	bad.Error = true
	check(false, bad, add(api))
	other := request
	other.Session = 1
	check(false, other, add(api))
	unrelated := request
	unrelated.Result = "waiting: sample-service-copy — another account"
	check(false, unrelated, add(mcp))
	ready := request
	ready.Result = "ready: sample-service (use this name)"
	check(true, ready, add(mcp))
	rule.EvenFailed = false
	check(false, request, add(api))
}
