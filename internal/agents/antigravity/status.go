package antigravity

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/preflight"
)

const statusTimeout = 25 * time.Second

func statusScript(envPrefix string) string {
	return envPrefix + agents.FindBinary(Binary) + `if [ -z "$bin" ]; then echo "HL-NOBIN"; exit 0; fi
echo "HL-VERSION"; "$bin" --version 2>/dev/null | head -n 1
echo "HL-STATUS"; "$bin" usage 2>&1; echo "HL-EXIT $?"
`
}

// Status is how Antigravity (`agy`) stands on the machine, from `agy usage` (its exit code says whether it is signed in).
func Status(ctx context.Context, sh agents.LoginRunner, envDir string) hubproto.AgentStatus {
	st := hubproto.AgentStatus{Provider: hubproto.ProviderAntigravity, Login: hubproto.LoginUnknown}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	res, err := sh.RunLogin(ctx, statusScript(agents.EnvSourcePrefix(envDir, agents.Antigravity)))
	if err != nil {
		return st
	}
	parts := agents.Sections(res.Stdout)
	if _, none := parts["NOBIN"]; none {
		st.Login = hubproto.LoggedOut
		return st
	}
	st.Installed = true
	st.Version = preflight.Version(parts["VERSION"])
	exit, err := strconv.Atoi(parts["EXIT"])
	if err != nil {
		return st
	}
	if exit != 0 || strings.TrimSpace(parts["STATUS"]) == "" {
		st.Login = hubproto.LoggedOut
		return st
	}
	st.Login = hubproto.LoggedIn
	mode := hubproto.AuthSubscription
	st.AuthMode = &mode
	return st
}
