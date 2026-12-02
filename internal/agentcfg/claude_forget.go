package agentcfg

import (
	"errors"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// ErrKeyInEnvironment: the key Claude Code signs in with comes from the machine's environment, not from a file the
// page may change; signing out cannot erase it.
var ErrKeyInEnvironment = errors.New("agentcfg: the Claude key is set in the machine's environment")

// claudeKeyVars are the variables of a key sign-in of Claude Code: the key, and the address of the proxy it is for.
var claudeKeyVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", baseURLVar}

// ForgetClaudeKey is the rest of signing Claude Code out of a key: `claude auth logout` leaves the key in settings.json
// (env) and in the account file (primaryApiKey), so the page went on saying «вошли по ключу». Both are erased here;
// a key of the machine's environment stays and is said (ErrKeyInEnvironment).
func (s *Store) ForgetClaudeKey() error {
	if file, err := s.file(wire.ProviderClaude); err == nil && file != "" {
		if err := editJSON(file, func(obj *jsvalue.Object) {
			for _, k := range claudeKeyVars {
				drop(obj, "env", k)
			}
		}); err != nil {
			return err
		}
	}
	if s.cfg.ClaudeJSON != "" {
		if err := editJSON(s.cfg.ClaudeJSON, func(obj *jsvalue.Object) { obj.Delete("primaryApiKey") }); err != nil {
			return err
		}
	}
	for _, k := range claudeKeyVars[:2] {
		if s.cfg.Getenv(k) != "" {
			return ErrKeyInEnvironment
		}
	}
	return nil
}

// editJSON changes a JSON object file in place; a file that is not there, or is not an object, is left alone.
func editJSON(path string, change func(*jsvalue.Object)) error {
	raw, err := readFile(path)
	if err != nil || len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	obj, err := jsonObject(raw)
	if err != nil {
		return nil
	}
	change(obj)
	out := append(jsvalue.Stringify(obj, "  "), '\n')
	if string(out) == string(raw) {
		return nil
	}
	return writeFile(path, out)
}

// ClaudeProxy is the one proxy of Claude Code's own settings (env ANTHROPIC_BASE_URL) and the key typed for it
// (ANTHROPIC_AUTH_TOKEN, else ANTHROPIC_API_KEY); base is "" when none is set.
func (s *Store) ClaudeProxy() (base, key string) {
	file, err := s.file(wire.ProviderClaude)
	if err != nil {
		return "", ""
	}
	raw, err := readFile(file)
	if err != nil || len(raw) == 0 {
		return "", ""
	}
	obj, err := jsonObject(raw)
	if err != nil {
		return "", ""
	}
	text := func(name string) string {
		v, _ := dig(obj, "env", name)
		str, _ := v.(string)
		return strings.TrimSpace(str)
	}
	key = text("ANTHROPIC_AUTH_TOKEN")
	if key == "" {
		key = text("ANTHROPIC_API_KEY")
	}
	return text(baseURLVar), key
}
