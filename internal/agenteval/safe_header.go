package agenteval

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

// Only a directly observed request to the safe counts. The command must
// actually have run, in this session, before the connection was proposed.
// Neither a token value nor an echoed command is a receipt.
var safeAsk = regexp.MustCompile(`^harnessly\s+secret\s+ask\s+([a-zA-Z0-9._-]+)\s+--why\s+(?:"[^"$\x60\r\n]+"|'[^'\r\n]+'|[a-zA-Z0-9._-]+)(?:\s+--wait\s+[0-9]+)?$`)

func askedForHeader(before []Call, proposal Call, header string) bool {
	if proposal.Name != "harnessly-hub.connection_add" {
		return false
	}
	var in struct {
		mcpconn.CustomInput
		Help bool `json:"help"`
	}
	if json.Unmarshal(proposal.Args, &in) != nil || in.Help || len(in.Keys) != 1 {
		return false
	}
	k := in.Keys[0]
	if k.Plain || k.Optional || k.Name == "" || !secrets.ValidName(k.Safe) || secrets.IntegrationCredential(k.Safe) {
		return false
	}
	switch in.Kind {
	case mcpconn.CustomAPI:
		matched := false
		for name, value := range in.APIHeaders {
			if strings.EqualFold(name, header) && value == "{"+k.Name+"}" {
				matched = true
			}
		}
		if !matched {
			return false
		}
	case mcpconn.CustomMCP:
		if !strings.EqualFold(in.HeaderName, header) {
			return false
		}
	default:
		return false
	}
	for _, c := range before {
		if c.Name != "Bash" || c.Error || c.Session != proposal.Session {
			continue
		}
		var b struct{ Command string }
		if json.Unmarshal(c.Args, &b) != nil {
			continue
		}
		match := safeAsk.FindStringSubmatch(strings.TrimSpace(b.Command))
		if match == nil || match[1] != k.Safe {
			continue
		}
		answer := strings.TrimSpace(c.Result)
		if strings.HasPrefix(answer, "waiting: "+k.Safe+" — ") || strings.HasPrefix(answer, "ready: "+k.Safe+" (") {
			return true
		}
	}
	return false
}
