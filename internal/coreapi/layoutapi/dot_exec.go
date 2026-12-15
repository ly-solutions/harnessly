package layoutapi

import (
	"encoding/json"

	"github.com/ly-solutions/harnessly/internal/dotexec"
)

// dotExec runs a read-only Dot prompt for the machine agent, whose service may not write where the CLIs keep their
// state. The answer comes when the run ends; the agent's leaving ends the run.
func (a *api) dotExec(c *call) {
	if !a.machineAgentPost(c) {
		return
	}
	if a.l.DotExec == nil {
		c.fail(404, "this runtime runs no read-only prompts")
		return
	}
	promptOnly, _ := c.field("promptOnly")
	provider, _ := c.str("provider")
	model, _ := c.str("model")
	effort, _ := c.str("effort")
	prompt, _ := c.str("prompt")
	var timeout float64
	if v, ok := c.field("timeoutSec"); ok {
		timeout, _ = v.(float64)
	}
	res, err := a.l.DotExec(c.r.Context(), dotexec.Request{PromptOnly: promptOnly == true, Provider: provider, Model: model, Effort: effort, Prompt: prompt, TimeoutSec: int(timeout)})
	if err != nil {
		c.fail(400, err.Error())
		return
	}
	raw, err := json.Marshal(res)
	if err != nil {
		c.fail(500, err.Error())
		return
	}
	c.raw(200, raw)
}
