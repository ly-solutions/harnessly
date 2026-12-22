package hlcli

import (
	"encoding/json"
	"strings"
)

const chatAnswerUsage = `chat answer ID | chat answer ID GATE --allow | chat answer ID GATE --deny "why" | chat answer ID GATE --pick 2 [--pick 1,3]`

// chatAnswerBody reads the arguments of chat answer into the request.
func chatAnswerBody(args []string) (map[string]any, error) {
	body := map[string]any{}
	var pos, pick []string
	decide := func(d string) error {
		if have, ok := body["decision"]; ok && (have != d || d != "pick") {
			return usageErr("%s", chatAnswerUsage)
		}
		body["decision"] = d
		return nil
	}
	for i := 0; i < len(args); i++ {
		name, val, hasVal := strings.Cut(args[i], "=")
		if !strings.HasPrefix(name, "--") {
			pos = append(pos, args[i])
			continue
		}
		if name == "--allow" && !hasVal {
			if err := decide("allow"); err != nil {
				return nil, err
			}
			continue
		}
		if name != "--deny" && name != "--pick" {
			return nil, usageErr("%s", chatAnswerUsage)
		}
		if !hasVal {
			if i++; i >= len(args) {
				return nil, usageErr("%s needs a value", name)
			}
			val = args[i]
		}
		if err := decide(strings.TrimPrefix(name, "--")); err != nil {
			return nil, err
		}
		if name == "--deny" {
			body["reason"] = val
		} else {
			pick = append(pick, val)
			body["pick"] = pick
		}
	}
	_, decided := body["decision"]
	if len(pos) == 0 || len(pos) > 2 || (len(pos) == 2) != decided {
		return nil, usageErr("%s", chatAnswerUsage)
	}
	body["id"] = pos[0]
	if decided {
		body["gate"] = pos[1]
	}
	return body, nil
}

// chatAnswer is `harnessly chat answer`: the permission or the question a chat this one delegated stands on, and its
// answer, as the MCP tool answer_gate gives it. The machine tells which chat asks by the connection.
func (c *cli) chatAnswer(args []string) error {
	body, err := chatAnswerBody(args)
	if err != nil {
		return err
	}
	status, raw, err := c.call("POST", "/api/cli/chat/answer", nil, body)
	if err != nil {
		return err
	}
	if status >= 300 {
		var e struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Detail != "" {
			return fail("%s", e.Detail)
		}
		return apiError(status, raw)
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var r struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return fail("the machine returned invalid JSON")
	}
	c.out("%s\n", strings.TrimRight(r.Text, "\n"))
	return nil
}
