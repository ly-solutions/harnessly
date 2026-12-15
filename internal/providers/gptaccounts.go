package providers

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
)

// Each sign-in gets its own loopback port, client key and relay secret. A running
// conversation keeps its identity when another account is selected elsewhere.
type accountProxies struct {
	mu   sync.Mutex
	byID map[string]*GPTProxy
}

func (g *GPTProxy) accountProxy(p Preset) *GPTProxy {
	g.accounts.mu.Lock()
	defer g.accounts.mu.Unlock()
	if g.accounts.byID == nil {
		g.accounts.byID = make(map[string]*GPTProxy)
	}
	if proxy := g.accounts.byID[p.ID]; proxy != nil {
		return proxy
	}
	proxy := &GPTProxy{
		accountProfile: p.ID,
		Dir:            filepath.Join(g.Dir, "accounts", p.ID), OnFile: g.OnFile, OffFile: g.OffFile,
		Login:     &CodexLogin{Path: filepath.Join(p.Home, "auth.json")},
		RelayBase: g.RelayBase, FastTier: g.FastTier, Command: g.Command,
		FastPane: func(pane, socket string) bool { return g.FastPane != nil && g.FastPane(pane, socket) },
		Install: func(ctx context.Context, _ string) (string, error) {
			if g.Install != nil {
				return g.Install(ctx, g.Dir)
			}
			return InstallProxy(ctx, g.Dir, nil)
		},
	}
	g.accounts.byID[p.ID] = proxy
	return proxy
}

func (g *GPTProxy) accountList() map[string]*GPTProxy {
	g.accounts.mu.Lock()
	defer g.accounts.mu.Unlock()
	out := make(map[string]*GPTProxy, len(g.accounts.byID))
	for id, p := range g.accounts.byID {
		out[id] = p
	}
	return out
}

// Dispatch by the proxy's runtime-generated secret only. Never accept an
// account selector from a model name, a URL or a caller-provided account ID.
func (g *GPTProxy) AccountRelay() http.Handler {
	main := g.Relay()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !main.Allow(r) && g.On() {
			for id, proxy := range g.accountList() {
				relay := proxy.Relay()
				if !relay.Allow(r) {
					continue
				}
				if p, ok := Find(id); ok && p.Home != "" && filepath.Join(p.Home, "auth.json") == proxy.Login.Path {
					relay.ServeHTTP(w, r)
					return
				}
			}
		}
		main.ServeHTTP(w, r)
	})
}

// Resume only previously used accounts after a runtime restart.
func (g *GPTProxy) ResumeAccounts() {
	for _, p := range Presets() {
		if p.Home == "" || !p.Switched {
			continue
		}
		proxy := g.accountProxy(p)
		if _, err := os.Stat(proxy.portFile()); err == nil {
			proxy.Resume()
		}
	}
}

func (g *GPTProxy) ForgetAccount(id string) {
	g.accounts.mu.Lock()
	proxy := g.accounts.byID[id]
	delete(g.accounts.byID, id)
	g.accounts.mu.Unlock()
	if proxy != nil {
		proxy.Close()
	}
}
