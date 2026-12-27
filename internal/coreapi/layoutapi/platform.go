package layoutapi

import (
	"regexp"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/vault"
)

var (
	uuidRe       = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	intentTabRe  = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
	maxIntentIDs = 20
)

// POST /<platform>/state-changed: the machine agent wrote a layout or the workspace list the cluster changed.
func (a *api) stateChanged(c *call) {
	if c.r.Method != "POST" {
		c.methodNotAllowed("POST")
		return
	}
	if !a.d.CLIToken(c.r) {
		c.fail(403, "Forbidden")
		return
	}
	name, _ := c.str("name")
	if err := a.d.Store.StateChanged(name); err != nil {
		c.fail(400, "unknown state file")
		return
	}
	c.reply(200, jsvalue.NewObject("ok", true))
}

func intentsJSON(list []*jsvalue.Object) *jsvalue.Object {
	arr := make([]any, len(list))
	for i, it := range list {
		arr[i] = it
	}
	return jsvalue.NewObject("intents", arr)
}

// GET, POST /<platform>/pane-intents: what the agent asked the pane of a conversation, and which of it a page applied.
func (a *api) paneIntents(c *call) {
	if !a.d.Session(c.r) {
		c.fail(403, "Forbidden")
		return
	}
	c.header.Set("Cache-Control", "no-store")
	switch c.r.Method {
	case "GET":
		tabID, ok := c.qString("tabId")
		if !ok || !intentTabRe.MatchString(tabID) {
			c.fail(400, msgNeedTab.String())
			return
		}
		c.reply(200, intentsJSON(a.d.Intents.List(tabID)))
	case "POST":
		if !c.contentTypeJSON() {
			c.fail(415, msgNeedJSON.String())
			return
		}
		tabID, ok := c.str("tabId")
		if !ok || !intentTabRe.MatchString(tabID) {
			c.fail(400, msgNeedTab.String())
			return
		}
		v, _ := c.field("ids")
		ids, isArr := v.([]any)
		valid := isArr && len(ids) <= maxIntentIDs
		var strs []string
		for _, id := range ids {
			s, isStr := id.(string)
			valid = valid && isStr && uuidRe.MatchString(s)
			strs = append(strs, s)
		}
		if !valid {
			c.fail(400, msgNeedIntentIDs.String())
			return
		}
		device, _ := c.field("device")
		if device != "desktop" && device != "phone" {
			c.fail(400, msgBadDevice.String())
			return
		}
		c.reply(200, intentsJSON(a.d.Intents.MarkApplied(tabID, strs, device.(string))))
	default:
		c.header.Set("Allow", "GET, POST")
		c.end(405)
	}
}

// resultGuard is what both bridges' result routes check before reading the answer; false when it already answered.
func (c *call) resultGuard() bool {
	if !c.a.d.Session(c.r) {
		c.fail(403, "Forbidden")
		return false
	}
	c.header.Set("Cache-Control", "no-store")
	if c.r.Method != "POST" {
		c.header.Set("Allow", "POST")
		c.end(405)
		return false
	}
	if !c.contentTypeJSON() {
		c.fail(415, msgNeedJSON.String())
		return false
	}
	return true
}

// POST /<platform>/vault-result: the person's page reports how a login the agent asked for went.
func (a *api) vaultResult(c *call) {
	if !c.resultGuard() {
		return
	}
	id, _ := c.str("id")
	result := vault.ParseResult(c.body)
	if !uuidRe.MatchString(id) || result == nil {
		c.fail(400, msgBadResult.String())
		return
	}
	if !a.d.Vault.Answer(id, *result) {
		c.fail(404, msgVaultAskGone.String())
		return
	}
	c.reply(200, jsvalue.NewObject("accepted", true))
}
