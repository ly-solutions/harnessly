package hlcli

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/appmcp"
	"github.com/ly-solutions/harnessly/internal/apps"
)

var (
	commandReference = regexp.MustCompile("(?m)(?:^\\s*|\x60)harnessly[ \\t]+((?:--json[ \\t]+)?[a-z][a-z0-9-]*)([^\x60\\r\\n]*)")
	documentedFlag   = regexp.MustCompile(`(?:^|[\s\[|])(--[a-z][a-z0-9-]*)\b`)
	cliFlagLiteral   = regexp.MustCompile(`^--[a-z][a-z0-9-]*=?$`)
)

// TestAgentSurfaceDocumentation checks executable examples in the current skills, docs, workspace prompts and CLI help.
// It parses dispatch and flag literals from Go without executing any commands. Families with their own flag parsers
// get a tighter check. Historical implementation plans and dynamically offered app/provider tools are outside this check.
func TestAgentSurfaceDocumentation(t *testing.T) {
	roots := map[string]bool{"heavy": true, appmcp.Command: true}
	dispatch := readSyntax(t, "hlcli.go")
	for _, decl := range dispatch.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || fn.Name.Name != "run" {
			continue
		}
		for _, stmt := range fn.Body.List {
			sw, ok := stmt.(*ast.SwitchStmt)
			if ok {
				for _, node := range sw.Body.List {
					for _, expr := range node.(*ast.CaseClause).List {
						roots[goString(expr)] = true
					}
				}
			}
		}
	}

	groups := map[string][]string{
		"dot":    {"dot.go", "dot_watch.go"},
		"widget": {"widget.go", "widget_catalog.go"},
		"issue":  {"connections.go"},
		"issues": {"connections.go"},
		"page":   {"connections.go"},
		"pages":  {"connections.go"},
	}
	flags := map[string]map[string]bool{}
	for name, files := range groups {
		accepted := map[string]bool{"--json": true, "--workspace": true, "--help": true}
		for _, file := range files {
			syntax := readSyntax(t, file)
			ast.Inspect(syntax, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BasicLit:
					if v := goString(n); cliFlagLiteral.MatchString(v) {
						accepted[strings.TrimSuffix(v, "=")] = true
					}
				case *ast.AssignStmt:
					// dotSearch adds flags to its parseFlags map only for graph searches.
					for _, lhs := range n.Lhs {
						index, ok := lhs.(*ast.IndexExpr)
						if !ok {
							continue
						}
						if id, ok := index.X.(*ast.Ident); ok && id.Name == "flags" {
							if key := goString(index.Index); key != "" {
								accepted["--"+key] = true
							}
						}
					}
				case *ast.SwitchStmt:
					if file == "widget.go" {
						if key, ok := n.Tag.(*ast.Ident); ok && key.Name == "key" {
							for _, clause := range n.Body.List {
								for _, option := range clause.(*ast.CaseClause).List {
									accepted["--"+goString(option)] = true
								}
							}
						}
					}
				case *ast.CallExpr:
					fn, ok := n.Fun.(*ast.Ident)
					if !ok || fn.Name != "parseFlags" || len(n.Args) < 2 {
						break
					}
					if options, ok := n.Args[1].(*ast.CompositeLit); ok {
						for _, entry := range options.Elts {
							if option, ok := entry.(*ast.KeyValueExpr); ok {
								accepted["--"+goString(option.Key)] = true
							}
						}
					}
				}
				return true
			})
		}
		flags[name] = accepted
	}

	for sub, options := range previewSwitches {
		accepted := map[string]bool{"--workspace": true, "--help": true}
		for _, name := range append(append([]string{}, options...), previewValued[sub]...) {
			accepted["--"+name] = true
		}
		flags["preview "+sub] = accepted
	}

	previewRaw, err := os.ReadFile("../../internal/preview/devtools/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var preview []struct{ Name string }
	if err := json.Unmarshal(previewRaw, &preview); err != nil {
		t.Fatal(err)
	}
	toolSets := map[string]map[string]bool{"harnessly-preview": {}, "harnessly-hub": {}}
	for _, tool := range preview {
		toolSets["harnessly-preview"][tool.Name] = true
	}
	hubFiles, err := filepath.Glob("../../internal/mcpconn/hub*.go")
	if err != nil {
		t.Fatal(err)
	}
	declarations := map[string]ast.Expr{}
	for _, file := range hubFiles {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		for _, decl := range readSyntax(t, file).Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				if len(value.Names) == 1 && len(value.Values) == 1 {
					declarations[value.Names[0].Name] = value.Values[0]
				}
			}
		}
	}
	hubList, ok := declarations["hubTools"].(*ast.CompositeLit)
	if !ok {
		t.Fatal("cannot read the hub tool list")
	}
	for _, elt := range hubList.Elts {
		if ident, ok := elt.(*ast.Ident); ok {
			elt = declarations[ident.Name]
		}
		def, ok := elt.(*ast.CompositeLit)
		if !ok {
			t.Fatal("cannot read a hub tool definition")
		}
		name := ""
		for _, field := range def.Elts {
			if kv, ok := field.(*ast.KeyValueExpr); ok && goString(kv.Key) == "name" {
				name = goString(kv.Value)
				break
			}
		}
		if name == "" {
			t.Fatal("unnamed hub tool definition")
		}
		toolSets["harnessly-hub"][name] = true
	}
	hubDoc, err := os.ReadFile("../../docs/mcp-connections.md")
	if err != nil {
		t.Fatal(err)
	}
	_, hubSection, ok := strings.Cut(string(hubDoc), "### The hub\n")
	if !ok {
		t.Fatal("missing MCP hub reference section")
	}
	hubSection, _, _ = strings.Cut(hubSection, "\n## ")
	hubRows := regexp.MustCompile("(?m)^\\| \x60([a-z][a-z0-9_]*)\\(")
	hubDocumented := map[string]bool{}
	for _, m := range hubRows.FindAllStringSubmatch(hubSection, -1) {
		hubDocumented[m[1]] = true
		if !toolSets["harnessly-hub"][m[1]] {
			t.Errorf("docs/mcp-connections.md: unknown hub tool %q", m[1])
		}
	}
	for name := range toolSets["harnessly-hub"] {
		if !hubDocumented[name] {
			t.Errorf("docs/mcp-connections.md: no reference row for hub tool %q", name)
		}
	}
	previewRef := regexp.MustCompile("\x60(preview_[a-z0-9_]+)\x60")
	toolsRef := regexp.MustCompile("\x60(harnessly-hub|harnessly-preview|harnessly-app)[.]([a-z][a-z0-9_]+)\x60")
	check := func(source, content string) {
		for _, m := range previewRef.FindAllStringSubmatch(content, -1) {
			if !toolSets["harnessly-preview"][m[1]] {
				t.Errorf("%s: unknown preview MCP tool %q", source, m[1])
			}
		}
		for _, m := range toolsRef.FindAllStringSubmatch(content, -1) {
			known := toolSets[m[1]][m[2]]
			if m[1] == "harnessly-app" {
				known = (apps.HostTools{}).Has(m[2])
			}
			if !known {
				t.Errorf("%s: unknown MCP tool %s", source, m[0])
			}
		}
		fenced := false
		// Markdown prose needs inline code to be considered a reference. Code blocks and executable help also
		// contain bare command examples. Keep line positions for actionable diagnostics.
		lines := strings.Split(content, "\n")
		for i, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				fenced = !fenced
			} else if strings.HasSuffix(source, ".md") && !fenced {
				lines[i] = "." + line
			}
		}
		content = strings.Join(lines, "\n")
		for _, m := range commandReference.FindAllStringSubmatchIndex(content, -1) {
			name := strings.TrimPrefix(content[m[2]:m[3]], "--json ")
			args := content[m[4]:m[5]]
			// Comments, chained commands, and prose after a description break are not command arguments.
			if i := strings.IndexAny(args, "#;"); i >= 0 {
				args = args[:i]
			}
			for _, stop := range []string{" — ", " && ", " | harnessly ", " \x60"} {
				if i := strings.Index(args, stop); i >= 0 {
					args = args[:i]
				}
			}
			line := 1 + strings.Count(content[:m[2]], "\n")
			if !roots[name] {
				t.Errorf("%s:%d: unknown command %q", source, line, name)
				continue
			}
			flagGroup := name
			if name == "preview" {
				if fields := strings.Fields(args); len(fields) != 0 && !strings.HasPrefix(fields[0], "-") && !strings.HasPrefix(fields[0], "<") {
					flagGroup += " " + fields[0]
					if flags[flagGroup] == nil {
						t.Errorf("%s:%d: unknown subcommand %q", source, line, flagGroup)
					}
				}
			}
			for _, f := range documentedFlag.FindAllStringSubmatch(args, -1) {
				if known := flags[flagGroup]; known != nil && !known[f[1]] {
					t.Errorf("%s:%d: no flag %s in %s", source, line, f[1], name)
				}
			}
		}
	}
	check("harnessly --help", helpText)
	for cmd, help := range commandHelp {
		check("harnessly help "+cmd, help)
	}
	for _, root := range []string{"../../docs", "../../skills/upstream/agent-skills/plugins/harnessly", "../../cmd/runtime"} {
		if err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "superpowers" {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".md") && !(strings.HasSuffix(name, "_prompt.go") && root == "../../cmd/runtime") {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			check(path, string(raw))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func readSyntax(t *testing.T, path string) *ast.File {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func goString(expr ast.Expr) string {
	if literal, ok := expr.(*ast.BasicLit); ok && literal.Kind == token.STRING {
		s, _ := strconv.Unquote(literal.Value)
		return s
	}
	return ""
}
