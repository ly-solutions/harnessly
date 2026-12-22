package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/diag"
	"github.com/ly-solutions/harnessly/internal/hub/installation"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hub/switches"
)

const configUsage = `usage: hub config check [--file F] [--json]            check the installation document
       hub config explain [KEY] [--org SLUG] [--json]   say what a value is and where it comes from
       hub config schema                                print the document's JSON Schema

The document is the file HUB_INSTALLATION_FILE names, or the text in HUB_INSTALLATION (docs/hub/installation.md).
check exits 0 when the document can be used (warnings are printed) and 2 when it cannot. With --file it needs no other
setting. explain takes a path such as machines.memory or features.secrets.vault; --org also reads the hub's database.
`

// runConfig is `hub config`: the installation document, without starting the hub.
func runConfig(ctx context.Context, args []string, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	bad := func(format string, a ...any) int {
		fmt.Fprintf(stderr, format+"\n\n%s", append(a, configUsage)...)
		return 2
	}
	if len(args) == 0 {
		return bad("hub config needs a command")
	}
	cmd, args := args[0], args[1:]
	var file, org, key string
	asJSON := false
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--json":
			asJSON = true
		case (a == "--file" && cmd == "check" || a == "--org" && cmd == "explain") && i+1 < len(args):
			i++
			if a == "--file" {
				file = args[i]
			} else {
				org = args[i]
			}
		case cmd == "explain" && key == "" && a != "" && a[0] != '-':
			key = a
		default:
			return bad("hub config %s: unexpected %q", cmd, a)
		}
	}
	switch cmd {
	case "check":
		return configCheck(file, asJSON, lookup, stdout, stderr)
	case "explain":
		return configExplain(ctx, key, org, asJSON, lookup, stdout, stderr)
	case "schema":
		return writeJSON(stdout, installation.Schema())
	case "help", "-h", "--help":
		fmt.Fprint(stdout, configUsage)
		return 0
	}
	return bad("hub config: unknown command %q", cmd)
}

func writeJSON(w io.Writer, v any) int {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return 1
	}
	return 0
}

// withoutDocument is the environment without the installation document.
func withoutDocument(lookup func(string) (string, bool)) func(string) (string, bool) {
	return func(name string) (string, bool) {
		if name == "HUB_INSTALLATION" || name == "HUB_INSTALLATION"+"_FILE" {
			return "", false
		}
		return lookup(name)
	}
}

func configCheck(file string, asJSON bool, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	var doc *installation.Document
	var problems []installation.Problem
	if file != "" {
		doc, problems = config.ReadInstallationFile(file)
	} else if doc, problems = config.ReadInstallation(lookup); doc == nil && len(problems) == 0 {
		fmt.Fprintln(stderr, "no installation document: set HUB_INSTALLATION_FILE, or give one with --file")
		return 2
	}
	// What the hub can serve is known only where its settings are: in CI, beside the document alone, it is not.
	hubKnown := false
	if doc != nil {
		if cfg, err := config.Load(withoutDocument(lookup)); err == nil {
			hubKnown = true
			problems = append(problems, doc.Check(hubFacts(cfg))...)
			problems = append(problems, seedProblems(cfg)...)
		} else if file == "" {
			printConfigError(stderr, err)
			return 2
		}
	}
	valid := len(installation.Errors(problems)) == 0
	if asJSON {
		out := map[string]any{"valid": valid, "problems": problems, "hubChecked": hubKnown}
		if problems == nil {
			out["problems"] = []installation.Problem{}
		}
		if doc != nil {
			out["source"], out["hash"] = doc.Source, doc.Hash()
		}
		writeJSON(stdout, out)
	} else {
		printProblems(stderr, installation.Errors(problems))
		printProblems(stdout, installation.Warnings(problems))
		if valid {
			fmt.Fprintf(stdout, "%s is valid, hash %s\n", doc.Source, doc.ShortHash())
			if !hubKnown {
				fmt.Fprintln(stdout, "the hub's own HUB_ settings are not here, so what it can serve was not checked")
			}
		}
	}
	if !valid {
		return 2
	}
	return 0
}

// hubFacts is what the hub's configuration and its code say about the things the document names.
func hubFacts(cfg *config.Config) installation.Hub {
	h := cfg.InstallationHub()
	h.SwitchesBuiltin = switches.DefaultOn
	return h
}

// seedProblems is what is wrong with HUB_SWITCHES. The hub starts without its rows and says so only in its log.
func seedProblems(cfg *config.Config) []installation.Problem {
	if cfg.Switches == "" {
		return nil
	}
	if _, err := switches.ParseSeeds(cfg.Switches); err != nil {
		return []installation.Problem{{Code: installation.CodeWarning, Path: "HUB_SWITCHES", Warning: true,
			Message: "not used: " + err.Error(), Hint: `each row is {"feature": "...", "person": "...", "machine": "...", "enabled": true}`}}
	}
	return nil
}

func printProblems(w io.Writer, ps []installation.Problem) {
	docs := map[string]bool{}
	for _, p := range ps {
		mark := ""
		if p.Warning {
			mark = "warning: "
		}
		fmt.Fprintf(w, "%s  %s%s\n", p.Code, mark, p.Text())
		if p.Hint != "" {
			fmt.Fprintf(w, "  what to do: %s\n", p.Hint)
		}
		docs[p.Code] = true
	}
	for _, code := range []string{installation.CodeField, installation.CodeSecret, installation.CodeWarning} {
		if docs[code] {
			fmt.Fprintf(w, "  docs:       %s\n", diag.Link(code))
		}
	}
}

// printConfigError prints why the configuration cannot be used: the variables' problems, then the document's, each
// with its place.
func printConfigError(w io.Writer, err error) {
	var le *config.LoadError
	if !errors.As(err, &le) || len(le.Installation) == 0 {
		fmt.Fprint(w, diag.Describe(configProblem(err)))
		return
	}
	if len(le.Problems) > 0 {
		fmt.Fprint(w, diag.Describe(configProblem(&config.LoadError{Problems: le.Problems})))
	}
	printProblems(w, le.Installation)
}

func configExplain(ctx context.Context, key, org string, asJSON bool, lookup func(string) (string, bool), stdout, stderr io.Writer) int {
	cfg, err := config.Load(lookup)
	if err != nil {
		printConfigError(stderr, err)
		return 2
	}
	facts := hubFacts(cfg)
	if org != "" {
		if err := readOrg(ctx, cfg, org, &facts); err != nil {
			fmt.Fprintln(stderr, "hub config explain:", err)
			return 1
		}
	}
	entries, err := cfg.Installation.Explain(facts, key)
	if err != nil {
		fmt.Fprintln(stderr, "hub config explain:", err)
		return 2
	}
	if asJSON {
		return writeJSON(stdout, map[string]any{"document": cfg.InstallationLine(), "values": entries})
	}
	fmt.Fprintf(stdout, "installation document: %s\n", cfg.InstallationLine())
	for _, e := range entries {
		fmt.Fprint(stdout, e.Text())
	}
	return 0
}

// readOrg adds the rows of the database: the organization's choice of flags and the switches' rows. It only reads, and
// does not make a database that is not there.
func readOrg(ctx context.Context, cfg *config.Config, slug string, facts *installation.Hub) error {
	if path := cfg.SQLitePath(); path != "" {
		if _, err := os.Stat(path); err != nil {
			return fmt.Errorf("no database %s: %w", filepath.Base(path), err)
		}
	}
	db, err := connectDB(ctx, cfg, logger(io.Discard, "error"))
	if err != nil {
		return err
	}
	defer db.Close()
	o, err := db.S().OrgBySlug(ctx, slug)
	if store.IsNotFound(err) {
		return fmt.Errorf("no organization is called %q", slug)
	} else if err != nil {
		return err
	}
	rows, err := db.S().OrgFeatures(ctx, o.ID)
	if err != nil {
		return err
	}
	facts.Org, facts.OrgFeatures = o.Slug, map[string]bool{}
	for _, f := range rows {
		facts.OrgFeatures[f.Feature] = f.Enabled
	}
	list, err := db.S().ListSwitches(ctx, "")
	if err != nil {
		return err
	}
	facts.SwitchRows, facts.SwitchPersonal = map[string]bool{}, map[string]int{}
	for _, w := range list {
		if w.Person == store.Wildcard && w.Machine == store.Wildcard {
			facts.SwitchRows[w.Feature] = w.Enabled
		} else {
			facts.SwitchPersonal[w.Feature]++
		}
	}
	return nil
}
