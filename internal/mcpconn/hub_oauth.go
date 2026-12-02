package mcpconn

// OAuthEndpoints are an MCP server's OAuth endpoints as the probe discovered them: what a connection the hub keeps
// signs in with through the hub (docs/hub/sources.md «OAuth в хабе»; the hub never fetches metadata itself).
type OAuthEndpoints struct {
	Authorize, Token, Register, Scope, Resource string
}

// OAuthEndpoints of a probed server; false when it does not sign in with OAuth.
func (p *ProbeResult) OAuthEndpoints() (OAuthEndpoints, bool) {
	if p == nil || p.oauth == nil || p.oauth.Token == "" || p.oauth.Authorize == "" {
		return OAuthEndpoints{}, false
	}
	d := p.oauth
	return OAuthEndpoints{Authorize: d.Authorize, Token: d.Token, Register: d.Register, Scope: d.Scope, Resource: d.Resource}, true
}
