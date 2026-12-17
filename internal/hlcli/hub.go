package hlcli

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/clients/hubsdk"
	"github.com/ly-solutions/harnessly/docs"
	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const hubHelp = `harnessly hub — manage the hub with the signed-in machine owner's current permissions
  harnessly hub catalog                         all supported methods and path templates
  harnessly hub guide [api|orgs|environment|analytics|limits|own-work|rollout-switches|org-triggers|machines-resources|builders|provider]
  harnessly hub call GET /api/orgs
  harnessly hub call GET /api/orgs/ORG
  harnessly hub call POST /api/orgs/ORG/teams '{"tenantId":"SPACE","name":"Support"}'
  harnessly hub call POST /api/spaces/SPACE/invites '{"emails":["user@example.com"],"teamId":"TEAM"}'
  harnessly hub call POST /api/spaces/SPACE/invites/link '{"days":2,"maxUses":1,"teamId":"TEAM"}'
  harnessly hub call PUT /api/orgs/ORG/teams/TEAM/members/USER '{}'
  harnessly hub call GET '/api/orgs/ORG/people?scope=team:TEAM&period=week'
  harnessly hub call GET '/api/orgs/ORG/env?scope=SPACE'
  harnessly hub call PATCH /api/orgs/ORG/env/entries/ENTRY '{"enabled":true}'
  harnessly hub call POST /api/machines/VM/debug '{"reason":"REPLACE with the actual reason, 10–500 characters"}'
  harnessly hub call GET '/api/v2/machines?machine=VM'
  harnessly hub batch '[{"method":"GET","path":"/api/me"},{"method":"GET","path":"/api/orgs"}]'
  harnessly hub result ID
JSON can also follow --body. Replace placeholders with visible IDs. One team per invite. Debug openings are logged and notify the owner.
Show the review URL to the person. Never approve for them. Use result ID within 10 minutes.
Pending is not success. Check each results[].status. The batch stops at the first error without rollback.
Do not retry a declined or uncertain change. No secrets in arguments. See harnessly hub guide for the Go SDK.
`

func (c *cli) manageHub(args []string) error {
	if len(args) == 0 {
		c.out("%s", hubHelp)
		return nil
	}
	var in hubproto.ManagementRequest
	var calls []hubsdk.Call
	switch args[0] {
	case "catalog":
		c.out("%s", hubsdk.Catalog())
		return nil
	case "guide":
		name := "management"
		if len(args) == 2 {
			name = args[1]
		}
		switch name {
		case "management", "api", "orgs", "environment", "analytics", "limits", "own-work", "rollout-switches", "org-triggers", "machines-resources", "builders", "provider":
			raw, err := docs.Guide.ReadFile("hub/" + name + ".md")
			if err != nil {
				return err
			}
			c.out("%s", raw)
			return nil
		default:
			return usageErr("unknown guide: see harnessly hub help")
		}
	case "result":
		if len(args) != 2 || args[1] == "" {
			return usageErr("harnessly hub result ID")
		}
		in.ID = args[1]
	case "call":
		if len(args) == 5 && args[3] == "--body" {
			args = []string{args[0], args[1], args[2], args[4]}
		}
		if len(args) < 3 || len(args) > 4 {
			return usageErr("harnessly hub call METHOD PATH [[--body] JSON]")
		}
		call := hubsdk.Call{Method: strings.ToUpper(args[1]), Path: args[2]}
		if len(args) == 4 {
			call.Body = json.RawMessage(args[3])
		}
		calls = []hubsdk.Call{call}
	case "batch":
		if len(args) != 2 || json.Unmarshal([]byte(args[1]), &calls) != nil {
			return usageErr("expected a JSON array of operations")
		}
	default:
		return usageErr("see harnessly hub help")
	}
	if in.ID == "" {
		if len(calls) < 1 || len(calls) > 12 {
			return usageErr("supply 1 to 12 operations")
		}
		for _, call := range calls {
			if err := call.Validate(); err != nil {
				return usageErr("%v", err)
			}
		}
		raw, err := json.Marshal(calls)
		if err != nil {
			return err
		}
		in.Calls = raw
	}
	status, raw, err := agent.CallLocal(c.env.Client, c.dataDir(), c.env.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.ManagementRoute, in, 25*time.Second)
	if err != nil {
		return fail("hub management requires a linked machine: %v", err)
	}
	if status != 200 {
		return fail("hub management (%d): %s", status, errText(raw))
	}
	var resp hubsdk.Response
	if json.Unmarshal(raw, &resp) != nil || resp.State == "" {
		return fail("unexpected hub response")
	}
	c.printRaw(raw)
	return nil
}
