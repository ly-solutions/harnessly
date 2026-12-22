package config

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/installation"
)

const installationVar = "HUB_INSTALLATION"

// SetByInstallation is the source of a flag that the installation document decides, where a HUB_* variable stands for
// one that a variable decides.
const SetByInstallation = "installation document"

// LoadError is every problem Load found: those of the variables, and those of the installation document with their
// places in it.
type LoadError struct {
	Problems     []string
	Installation []installation.Problem
}

func (e *LoadError) Error() string {
	all := append([]string{}, e.Problems...)
	for _, p := range e.Installation {
		all = append(all, p.Text())
	}
	return "configuration: " + strings.Join(all, "; ")
}

// ReadInstallation reads the installation document: the text in HUB_INSTALLATION, or the file HUB_INSTALLATION_FILE
// names (docs/hub/installation.md). An empty variable is no document, and then both answers are nil.
func ReadInstallation(lookup func(string) (string, bool)) (*installation.Document, []installation.Problem) {
	if v, ok := lookup(installationVar); ok && strings.TrimSpace(v) != "" {
		return installation.Parse([]byte(v), installationVar)
	}
	path, _ := lookup(installationVar + "_FILE")
	if path = strings.TrimSpace(path); path == "" {
		return nil, nil
	}
	return ReadInstallationFile(path)
}

// ReadInstallationFile reads one document from a file.
func ReadInstallationFile(path string) (*installation.Document, []installation.Problem) {
	source := filepath.Base(path)
	f, err := os.Open(path)
	if err == nil {
		defer f.Close()
		var raw []byte
		if raw, err = io.ReadAll(io.LimitReader(f, installation.MaxBytes+1)); err == nil {
			return installation.Parse(raw, source)
		}
	}
	return nil, []installation.Problem{{Code: installation.CodeField, Source: source, Message: "not readable: " + err.Error(),
		Hint: "HUB_INSTALLATION_FILE names a file the hub's user can read"}}
}

// loadInstallation takes the document into the configuration: what it says of the organizations' flags goes under the
// variables HUB_FEATURES_FORCE and HUB_FEATURES_DEFAULT, which win over it.
func (c *Config) loadInstallation(lookup func(string) (string, bool)) []installation.Problem {
	doc, problems := ReadInstallation(lookup)
	c.InstallationWarnings = installation.Warnings(problems)
	if errs := installation.Errors(problems); len(errs) > 0 || doc == nil {
		return errs
	}
	c.Installation = doc
	for name, f := range doc.Features {
		if f.Locked {
			if _, said := c.Features.Force[name]; !said {
				c.Features.Force[name] = f.On
				c.Features.ForcedBy[name] = SetByInstallation
			}
		} else if _, said := c.hubFacts.FeaturesDefault[name]; !said {
			c.Features.Default[name] = f.On
		}
	}
	return nil
}

// loadFeatures reads the instance's say over the organizations' flags.
func (c *Config) loadFeatures(get func(string) string, bad func(string, ...any)) {
	c.Features.Force = featureList(get("HUB_FEATURES_FORCE"), "HUB_FEATURES_FORCE", bad)
	c.Features.ForcedBy = map[string]string{}
	for n := range c.Features.Force {
		c.Features.ForcedBy[n] = "HUB_FEATURES_FORCE"
	}
	// What the instance puts on for an organization that has not chosen: the built-in list, then HUB_FEATURES_DEFAULT on
	// top of it (`name` adds, `-name` takes one of the built-in ones away).
	builtin := map[string]bool{}
	for _, n := range DefaultFeatures {
		builtin[n] = true
	}
	said := featureList(get("HUB_FEATURES_DEFAULT"), "HUB_FEATURES_DEFAULT", bad)
	c.Features.Default = maps.Clone(builtin)
	maps.Copy(c.Features.Default, said)
	c.hubFacts = installation.Hub{FeaturesForce: maps.Clone(c.Features.Force), FeaturesDefault: said, FeaturesBuiltin: builtin}
}

// InstallationHub is what the variables say about the things the installation document names, for its checks and
// explanations. The rows of the database and the hub's own defaults of the switches are for the caller to add.
func (c *Config) InstallationHub() installation.Hub {
	h := c.hubFacts
	h.SafeServer, h.Peers, h.Memory = c.SafeVault != nil, c.Peers, c.Memory
	h.FeaturesFixed = map[string]string{}
	for _, f := range c.EnvFeatures {
		h.FeaturesFixed[f] = "HUB_ENV_FEATURES"
	}
	if c.Machines.Resources {
		h.FeaturesFixed["machine.resources"] = "HUB_MACHINE_RESOURCES"
	}
	h.SwitchSeeds = map[string]bool{}
	var rows []struct {
		Feature, Person, Machine string
		Enabled                  bool
	}
	if json.Unmarshal([]byte(c.Switches), &rows) == nil {
		for _, r := range rows {
			if (r.Person == "" || r.Person == "*") && (r.Machine == "" || r.Machine == "*") {
				h.SwitchSeeds[r.Feature] = r.Enabled
			}
		}
	}
	return h
}

// SwitchDefaults are the rollout switches of the installation document; nil for none.
func (c *Config) SwitchDefaults() map[string]bool {
	if c.Installation == nil {
		return nil
	}
	return c.Installation.Switches
}

// InstallationLine is the document in one line, for the log and check-config.
func (c *Config) InstallationLine() string {
	if c.Installation == nil {
		return "none (HUB_INSTALLATION_FILE)"
	}
	return fmt.Sprintf("%s, hash %s", c.Installation.Source, c.Installation.ShortHash())
}
