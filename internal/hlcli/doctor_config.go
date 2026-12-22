package hlcli

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// machineConfig is the runtime's GET /api/cli/machine/config (cmd/runtime/hub_defaults.go).
type machineConfig struct {
	Source     string          `json:"source"`
	Hash       string          `json:"hash"`
	Linked     bool            `json:"linked"`
	New        bool            `json:"new"`
	PolicyFile string          `json:"policyFile"`
	Settings   []machineConfOf `json:"settings"`
	// Providers are the installation's model providers here (cmd/runtime/installation_providers.go).
	Providers []providerConf `json:"providers,omitempty"`
	// Checks are the installation's machine checks here (cmd/runtime/machine_checks_custom.go).
	Checks     []checkConf `json:"checks,omitempty"`
	NeedsSetup []string    `json:"needsSetup,omitempty"`
	SetupOff   bool        `json:"setupOff,omitempty"`
	SetupUnset bool        `json:"setupUnset,omitempty"`
}

type checkConf struct {
	ID      string        `json:"id"`
	Title   hubproto.Text `json:"title,omitzero"`
	State   string        `json:"state"`
	Detail  string        `json:"detail,omitempty"`
	At      int64         `json:"at,omitempty"`
	Running bool          `json:"running,omitempty"`
	Fix     bool          `json:"fix,omitempty"`
}

type providerConf struct {
	ID          string        `json:"id"`
	Title       hubproto.Text `json:"title"`
	Locked      bool          `json:"locked,omitempty"`
	State       string        `json:"state"`
	Secrets     []string      `json:"secrets,omitempty"`
	Message     string        `json:"message,omitempty"`
	PolicyUnset bool          `json:"policyUnset,omitempty"`
}

type machineConfOf struct {
	Key          string                   `json:"key"`
	Value        string                   `json:"value"`
	From         string                   `json:"from"`
	Installation *hubproto.MachineDefault `json:"installation"`
	Why          string                   `json:"why"`
	Applied      bool                     `json:"applied"`
	Variable     string                   `json:"variable"`
	Line         bool                     `json:"line"`
	Deviation    bool                     `json:"deviation"`
	NeedsLine    string                   `json:"needsLine"`
}

// harnessly doctor config: what the installation declared for this machine, and what is in force.
func (c *cli) doctorConfig(args []string) error {
	key := ""
	for _, a := range args {
		switch {
		case a == "--json":
		case key == "" && !strings.HasPrefix(a, "-"):
			key = strings.TrimPrefix(a, "machines.")
		default:
			return usageErr("doctor config takes one KEY and --json, got %q", a)
		}
	}
	provider, one := strings.CutPrefix(key, "providers.")
	providers := key == "providers" || one
	check, oneCheck := strings.CutPrefix(key, "checks.")
	check = strings.TrimPrefix(check, hubproto.CustomCheckPrefix)
	checks := key == "checks" || oneCheck
	if key != "" && !providers && !checks && !slices.Contains(hubproto.MachineDefaultKeys, key) {
		return usageErr("unknown setting %q (there are: machines.%s, providers, checks)", key, strings.Join(hubproto.MachineDefaultKeys, ", machines."))
	}
	raw, err := c.request("GET", "/api/cli/machine/config", nil, nil)
	if err != nil {
		return err
	}
	var conf machineConfig
	if err := json.Unmarshal(raw, &conf); err != nil {
		return fail("the runtime answered something else: %v", err)
	}
	unsent := len(conf.Checks) == 0 && slices.Contains(conf.NeedsSetup, hubproto.NeedsChecks)
	if key != "" {
		conf.Settings = slices.DeleteFunc(conf.Settings, func(s machineConfOf) bool { return s.Key != key })
		conf.Providers = slices.DeleteFunc(conf.Providers, func(p providerConf) bool { return !providers || one && p.ID != provider })
		conf.Checks = slices.DeleteFunc(conf.Checks, func(v checkConf) bool { return !checks || oneCheck && v.ID != check })
	}
	if one && len(conf.Providers) == 0 {
		return fail(locale.Pick("the installation has no provider %q for this machine", "у установки нет провайдера %q для этой машины"), provider)
	}
	if oneCheck && len(conf.Checks) == 0 && !unsent {
		return fail(locale.Pick("the installation has no check %q for this machine", "у установки нет проверки %q для этой машины"), check)
	}
	if c.json {
		if key == "" {
			c.printRaw(raw)
			return nil
		}
		one, _ := json.Marshal(conf)
		c.out("%s\n", one)
		return nil
	}
	if !conf.Linked {
		c.out("%s\n", locale.Pick("this machine is in no hub, so no installation declares anything for it",
			"эта машина не подключена к хабу, поэтому установка ничего для неё не задаёт"))
	}
	for _, s := range conf.Settings {
		c.out("%s", conf.text(s))
	}
	if key == "providers" && conf.Linked && len(conf.Providers) == 0 {
		c.out("%s\n", locale.Pick("the installation declares no model providers", "установка не задаёт провайдеров моделей"))
	}
	for _, p := range conf.Providers {
		c.out("%s", conf.provider(p))
	}
	if key == "" || checks {
		c.out("%s", conf.checksText(unsent, checks))
	}
	return nil
}

// checksText is the installation's checks with what each said. unsent: the document has some and the machine got none.
func (m machineConfig) checksText(unsent, asked bool) string {
	switch {
	case unsent && m.SetupOff:
		return "checks\n  " + locale.Pick("state", "состояние") + ": " + m.policyText(m.SetupUnset) + "\n"
	case unsent:
		return "checks\n  " + locale.Pick("state", "состояние") + ": " + agentText() + "\n"
	case len(m.Checks) == 0:
		if asked && m.Linked {
			return locale.Pick("the installation declares no checks for this machine\n", "установка не задаёт проверок для этой машины\n")
		}
		return ""
	}
	var b strings.Builder
	if asked && m.Source != "" {
		b.WriteString(locale.Pick("from", "откуда") + ": " + strings.Trim(m.document(), " ()") + "\n")
	}
	for _, v := range m.Checks {
		b.WriteString(strings.TrimRight("checks."+v.ID+"  "+v.Title.In(locale.Pick("en", "ru")), " ") + "\n")
		b.WriteString("  " + locale.Pick("state", "состояние") + ": " + m.checkState(v) + "\n")
	}
	return b.String()
}

func (m machineConfig) checkState(v checkConf) string {
	said := ""
	switch v.State {
	case "ok":
		said = locale.Pick("in order", "в порядке")
	case "failed":
		said = locale.Pick("not in order", "не в порядке")
	case "absent":
		said = locale.Pick("not for this machine, so it is not on the page", "не для этой машины, поэтому её нет на странице")
	case "unfinished":
		return locale.Pick("not finished yet; it is on the page when it is", "ещё не закончилась; появится на странице, когда закончится")
	case "policy":
		return m.policyText(m.SetupUnset)
	case "off":
		return locale.Pick("the runtime of this machine does no setup (RUNTIME_ENV_SETUP=off)", "рантайм этой машины не занимается настройкой (RUNTIME_ENV_SETUP=off)")
	case "words":
		return locale.Pick("a built-in check in the installation's words", "встроенная проверка со словами установки")
	case "hidden":
		return locale.Pick("a built-in check the installation hides", "встроенная проверка, скрытая установкой")
	case "unknown":
		return locale.Pick("this version of harnessly has no such built-in check", "в этой версии harnessly нет такой встроенной проверки")
	default:
		return v.State
	}
	if v.Detail != "" {
		said += ": " + v.Detail
	}
	if v.At > 0 {
		age := max(0, time.Since(time.UnixMilli(v.At))).Round(time.Second).String()
		said += locale.Pick(" ("+age+" ago)", " ("+age+" назад)")
	}
	if v.Running {
		said += locale.Pick(", looking again now", ", сейчас проверяется снова")
	}
	return said
}

// provider is one of the installation's providers with what became of it here.
func (m machineConfig) provider(p providerConf) string {
	head := "providers." + p.ID + "  " + p.Title.In(locale.Pick("en", "ru"))
	if p.Locked {
		head += locale.Pick(" (locked)", " (закреплён)")
	}
	return head + "\n  " + locale.Pick("state", "состояние") + ": " + m.providerState(p) + "\n"
}

func (m machineConfig) providerState(p providerConf) string {
	switch p.State {
	case "applied":
		return locale.Pick("applied", "подключён")
	case "waiting":
		names := strings.Join(p.Secrets, ", ")
		return locale.Pick("waiting for the secret "+names+": put it in your safe, or allow it for the provider's server",
			"ждёт секрет "+names+": положите его в сейф или разрешите для сервера провайдера")
	case "pending":
		return locale.Pick("the setup of this machine has not got to it yet", "настройка этой машины до него ещё не дошла")
	case "failed":
		return locale.Pick("not applied: ", "не подключён: ") + p.Message
	case "off":
		return locale.Pick("switched off by you or for this space; switch it on in Settings → Environment", "выключен вами или для этого пространства; включить: Настройки → Окружение")
	case "policy":
		return m.policyText(p.PolicyUnset)
	case "agent":
		return agentText()
	}
	return p.State
}

// policyText is why nothing that needs `setup` is here; unset: the policy file does not mention it.
func (m machineConfig) policyText(unset bool) string {
	file := cmp.Or(m.PolicyFile, "policy.toml")
	if unset {
		return locale.Pick(file+" has no `setup` line, so the policy does not allow setup. To allow it add: setup = true, then restart harnessly-agent",
			"в "+file+" нет строки `setup`, поэтому политика не разрешает настройку. Чтобы разрешить, добавьте: setup = true, затем перезапустите harnessly-agent")
	}
	return locale.Pick("the policy file of this machine does not allow setup ("+file+")", "файл политики этой машины не разрешает настройку ("+file+")")
}

func agentText() string {
	return locale.Pick("the agent of this machine is too old for it, or its runtime does no setup (RUNTIME_ENV_SETUP); update harnessly here",
		"агент этой машины слишком старый, либо рантайм не занимается настройкой (RUNTIME_ENV_SETUP); обновите harnessly здесь")
}

func (m machineConfig) text(s machineConfOf) string {
	var b strings.Builder
	line := func(name, text string) {
		b.WriteString("  " + name + ":" + strings.Repeat(" ", max(1, 13-utf8.RuneCountInString(name))) + text + "\n")
	}
	b.WriteString("machines." + s.Key + " = " + s.Value + "\n")
	from := map[string]string{
		"builtin":      locale.Pick("what a machine does by itself", "поведение машины по умолчанию"),
		"auto":         locale.Pick("the hub's built-in auto", "встроенное значение auto хаба"),
		"installation": locale.Pick("installation default", "значение установки") + m.document(),
		"machine":      locale.Pick("a line of this machine", "строка этой машины") + " (" + s.Variable + ")",
		"person":       locale.Pick("your choice in the settings of this machine", "ваш выбор в настройках этой машины"),
	}[s.From]
	line(locale.Pick("from", "откуда"), from)
	if !s.Line {
		line(locale.Pick("machine", "машина"), locale.Pick("no line of its own", "своей строки нет")+" ("+s.Variable+")")
	}
	def := s.Installation
	if def == nil {
		return b.String()
	}
	if s.Applied {
		line(locale.Pick("applied", "действует"), locale.Pick("yes", "да"))
	} else {
		wanted := def.Value
		if def.Locked {
			wanted += locale.Pick(", locked", ", закреплено")
		}
		if def.From == hubproto.FromInstallation {
			wanted += locale.Pick(" (installation)", " (установка)")
		} else {
			wanted += " (auto)"
		}
		line(locale.Pick("wanted", "задано"), wanted)
	}
	if why := m.why(s); why != "" {
		name := locale.Pick("not applied", "причина")
		if s.Applied {
			name = locale.Pick("note", "замечание")
		}
		line(name, why)
	}
	return b.String()
}

func (m machineConfig) document() string {
	if m.Source == "" {
		return ""
	}
	return " (" + m.Source + ", " + locale.Pick("hash", "хэш") + " " + m.Hash + ")"
}

// why is the reason in words, with what to do when there is something to do.
func (m machineConfig) why(s machineConfOf) string {
	switch s.Why {
	case "machine_line":
		if s.Deviation {
			return locale.Pick("the machine's own line wins; remove "+s.Variable+" to follow the installation",
				"действует строка машины; уберите "+s.Variable+", чтобы следовать установке")
		}
		return locale.Pick("the machine's own line wins", "действует строка машины")
	case "person":
		return locale.Pick("your own choice wins", "действует ваш выбор")
	case "refused":
		return locale.Pick("RUNTIME_HUB_DEFAULTS of this machine refuses it", "отклонено строкой RUNTIME_HUB_DEFAULTS этой машины")
	case "existing_machine":
		if s.Key == "safe" && s.NeedsLine == "" {
			return locale.Pick("the machine was registered before the installation had defaults; move its safe in Settings → Machines or with: harnessly settings set safe.place hub",
				"машина зарегистрирована до появления значений установки; перенесите её сейф в «Настройки → Машины» или командой: harnessly settings set safe.place hub")
		}
		return locale.Pick("the machine was registered before the installation had defaults; the document reaches it with applyTo: all, or set "+s.Variable+" here",
			"машина зарегистрирована до появления значений установки; документ затронет её с applyTo: all, либо задайте "+s.Variable+" здесь")
	case "not_served":
		return locale.Pick("the hub does not have this service now", "у хаба сейчас нет этой службы")
	case "policy_unmentioned":
		return locale.Pick(m.PolicyFile+" has no `peers` line. To allow it add: peers = true, then restart harnessly-agent",
			"в "+m.PolicyFile+" нет строки `peers`. Чтобы разрешить, добавьте: peers = true, затем перезапустите harnessly-agent")
	case "policy_off":
		return locale.Pick("the policy file of this machine does not allow it", "не разрешено файлом политики этой машины")
	case "observe":
		return locale.Pick("this machine is run by its own cluster; its operator lets the hub's service through with "+s.NeedsLine+"=on",
			"машиной управляет её кластер; её администратор разрешает службу хаба строкой "+s.NeedsLine+"=on")
	}
	return ""
}
