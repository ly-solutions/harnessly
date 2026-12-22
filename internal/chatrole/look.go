package chatrole

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// The rules of the commands that look but have a flag or an argument that writes a file or runs a program. A rule gets
// the words after the command, as the shell passes them; a word the shell has yet to work out (known) is refused where
// it could be such a flag.

var lookRules map[string]func([]string) bool

func init() {
	lookRules = map[string]func([]string) bool{
		"git": gitLook, "sort": sortLook, "sed": sedLook, "find": findLook, "/usr/bin/find": findLook,
		"grep": grepLook, "egrep": grepLook, "rg": grepLook, "tree": treeLook, "file": fileLook, "uniq": uniqLook,
		"date": dateLook, "printf": printfLook, "test": testLook, "[": testLook,
		"harnessly": func(words []string) bool {
			args, _, ok := productArgs(words)
			return ok && (slices.Contains([]string{"issue", "issues", "page", "pages", "connections", "status"}, args[0]) || productHelp(args))
		},
	}
}

var (
	assignment = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)
	// plainNames are variables that no program of a look takes a command or a path of programs from.
	plainNames = regexp.MustCompile(`^(LANG|LANGUAGE|LC_[A-Z]+|TZ|NO_COLOR|TERM|COLUMNS|[a-zA-Z]|dir|file|repo|ref|branch|base|commit|sha|id|name|query)$`)
)

// withoutAssignments takes VAR=value off the front of a step. ok is false when a variable could change what a command
// runs (PATH, GIT_EXTERNAL_DIFF, LD_PRELOAD…) or carry a flag past the rules.
func withoutAssignments(words []string) (rest []string, ok bool) {
	for len(words) > 0 {
		m := assignment.FindStringSubmatch(strings.TrimPrefix(strings.TrimPrefix(words[0], expanded), globbed))
		if m == nil {
			break
		}
		pager := (m[1] == "PAGER" || m[1] == "GIT_PAGER") && m[2] == "cat"
		if !known(words[:1]) || !pager && !plainNames.MatchString(m[1]) || strings.HasPrefix(m[2], "-") || strings.ContainsAny(m[2], " \t\n*?[") {
			return nil, false
		}
		words = words[1:]
	}
	return words, true
}

// longFlag tells whether w is the long flag name or an abbreviation of it, with a value or without: git and the GNU
// tools take any prefix. least is how much of the name makes w suspicious.
func longFlag(w, name string, least int) bool {
	w, _, _ = strings.Cut(w, "=")
	return len(w) >= least && strings.HasPrefix(name, w)
}

// gitReads are the subcommands of git that change nothing whatever their arguments, but for the flags gitLook refuses.
var gitReads = map[string]bool{"log": true, "status": true, "diff": true, "show": true, "blame": true, "grep": true, "ls-files": true,
	"rev-parse": true, "describe": true, "shortlog": true, "rev-list": true, "merge-base": true, "ls-tree": true, "cat-file": true,
	"for-each-ref": true}

var remoteName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]*$`)

func gitLook(words []string) bool {
	// The flags before the subcommand: a folder and what turns the pager and the locks off. -c, --exec-path and the
	// rest can name a program to run.
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		switch words[0] {
		case "--no-pager", "-P", "--no-optional-locks":
			words = words[1:]
		case "-C":
			if len(words) < 2 || !known(words[1:2]) {
				return false
			}
			words = words[2:]
		default:
			return false
		}
	}
	if len(words) == 0 {
		return false
	}
	sub, args := words[0], words[1:]
	flags := args
	if i := slices.Index(args, "--"); i >= 0 {
		flags = args[:i] // the rest are paths, whatever they look like
	}
	if !known(flags) {
		return false
	}
	switch sub {
	case "branch":
		return known(args) && branchLook(args)
	case "worktree", "stash":
		return known(args) && len(args) > 0 && args[0] == "list"
	case "remote":
		return len(args) == 0 || len(args) == 1 && (args[0] == "-v" || args[0] == "--verbose") || len(args) == 2 && args[0] == "get-url" && remoteName.MatchString(args[1])
	case "fetch":
		// It brings the commits to look at; a refspec, a helper's address or --upload-pack is more than that.
		for _, w := range args {
			if !remoteName.MatchString(w) && !slices.Contains([]string{"--all", "--prune", "-p", "--tags", "-t", "--no-tags", "--quiet", "-q"}, w) {
				return false
			}
		}
		return true
	}
	if !gitReads[sub] {
		return false
	}
	for _, w := range flags {
		if longFlag(w, "--output", 3) || longFlag(w, "--ext-diff", 4) || w != "--text" && longFlag(w, "--textconv", 4) ||
			longFlag(w, "--filters", 5) && sub == "cat-file" || longFlag(w, "--open-files-in-pager", 3) ||
			sub == "grep" && strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "O") {
			return false
		}
	}
	return true
}

// branchLook tells a `git branch` that only lists: its words are listing flags, the patterns of --list or a commit of
// --contains / --merged; -d, -m, --set-upstream-to and a bare name change something.
func branchLook(words []string) bool {
	list := false
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "-a" || w == "-r" || w == "-v" || w == "-vv" || w == "--all" || w == "--remotes" || w == "--show-current" ||
			w == "--no-color" || w == "--color" || strings.HasPrefix(w, "--format=") || strings.HasPrefix(w, "--sort="):
		case w == "-l" || w == "--list":
			list = true
		case w == "--contains" || w == "--merged" || w == "--no-merged" || w == "--points-at":
			if i++; i < len(words) && strings.HasPrefix(words[i], "-") {
				return false
			}
		case !strings.HasPrefix(w, "-") && list:
		default:
			return false
		}
	}
	return true
}

// sortLook tells a sort that only reads: every flag is one of a short list. Anything else (-o, --compress-program, a
// clustered -uo, a long prefix like --outp) is not taken for a look.
func sortLook(words []string) bool {
	if !known(words) {
		return false
	}
	for _, w := range words {
		if !strings.HasPrefix(w, "-") || w == "-" {
			continue
		}
		if strings.HasPrefix(w, "--") {
			switch w {
			case "--unique", "--reverse", "--numeric-sort", "--ignore-case", "--ignore-leading-blanks", "--human-numeric-sort",
				"--version-sort", "--stable", "--general-numeric-sort", "--month-sort", "--random-sort", "--dictionary-order":
				continue
			}
			if strings.HasPrefix(w, "--key=") || strings.HasPrefix(w, "--field-separator=") {
				continue
			}
			return false
		}
		// -k and -t carry their value in the same word or the next one; the other letters are plain switches.
		rest := w[1:]
		if rest[0] == 'k' || rest[0] == 't' {
			continue
		}
		for _, c := range rest {
			if !strings.ContainsRune("urnfbhVsgMRd", c) {
				return false
			}
		}
	}
	return true
}

// sedPrint is the one script of sed a look needs: print lines by number (sed -n '10,40p' file).
var sedPrint = regexp.MustCompile(`^[0-9]+(,([0-9]+|\$))?p$`)

func sedLook(words []string) bool {
	if !known(words) || len(words) < 2 || words[0] != "-n" || !sedPrint.MatchString(words[1]) {
		return false
	}
	return !slices.ContainsFunc(words[2:], func(w string) bool { return strings.HasPrefix(w, "-") })
}

// findWrite are the actions of find (and of bfs, which some agents run for it) that change or run something.
var findWrite = regexp.MustCompile(`^-(delete|rm|exec|execdir|ok|okdir|fls|fprint\w*)$`)

func findLook(words []string) bool {
	for _, w := range words {
		// An unquoted *.go cannot become an action; another pattern or a variable could.
		if !known([]string{w}) && !strings.HasPrefix(w, globbed+"*.") || findWrite.MatchString(w) {
			return false
		}
	}
	return true
}

// grepLook refuses the flags of ripgrep and of ugrep (which some agents run for grep) that run a program or write.
func grepLook(words []string) bool {
	for _, w := range words {
		name, _, _ := strings.Cut(w, "=")
		switch {
		case strings.HasPrefix(w, expanded+"$"), strings.HasPrefix(w, expanded+"{"), strings.HasPrefix(w, "---"):
			return false
		case strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "Q"):
			return false
		case name == "--pre", strings.HasPrefix(name, "--pre-"), strings.HasPrefix(name, "--hostname-bin"), strings.HasPrefix(name, "--pager"),
			strings.HasPrefix(name, "--view"), strings.HasPrefix(name, "--filter"), strings.HasPrefix(name, "--save-config"),
			strings.HasPrefix(name, "--config"), strings.HasPrefix(name, "--query"):
			return false
		}
	}
	return true
}

// treeLook refuses -o (a file to write) and -R (it writes 00Tree.html), alone or among other letters.
func treeLook(words []string) bool {
	return known(words) && !slices.ContainsFunc(words, func(w string) bool {
		return strings.HasPrefix(w, "--o") || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.ContainsAny(w, "oR")
	})
}

// fileLook refuses -C, which writes a compiled magic file.
func fileLook(words []string) bool {
	return known(words) && !slices.ContainsFunc(words, func(w string) bool {
		return longFlag(w, "--compile", 3) || strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.Contains(w, "C")
	})
}

var uniqFlag = regexp.MustCompile(`^-([cdDuiz]+|[fsw][0-9]+)$`)

// uniqLook lets one file at most: the second one is written.
func uniqLook(words []string) bool {
	if !known(words) {
		return false
	}
	files := 0
	for _, w := range words {
		if strings.HasPrefix(w, "-") {
			if !uniqFlag.MatchString(w) {
				return false
			}
		} else {
			files++
		}
	}
	return files <= 1
}

var dateFlag = regexp.MustCompile(`^(\+[\s\S]*|-[uRj]+|-I\w*|-v[-+0-9]\w*|--utc|--iso-8601(=\w+)?|--rfc-3339=\w+|--date=[\s\S]*)$`)

// dateLook lets date print a time; a bare number or -s sets the clock.
func dateLook(words []string) bool {
	if !known(words) {
		return false
	}
	for i := 0; i < len(words); i++ {
		if words[i] == "-d" || words[i] == "-r" {
			i++
			continue
		}
		if !dateFlag.MatchString(words[i]) {
			return false
		}
	}
	return true
}

// printfLook refuses -v: it sets a variable of the shell (PATH) for the next step.
func printfLook(words []string) bool {
	return len(words) == 0 || known(words[:1]) && !strings.HasPrefix(words[0], "-")
}

// testLook refuses a word a shell may work out as arithmetic, where an index can hold a command.
func testLook(words []string) bool {
	return !slices.ContainsFunc(words, func(w string) bool {
		return w == "-v" || w == "-R" || strings.Contains(w, "[") || strings.Contains(w, "$(") || strings.Contains(w, "`")
	})
}

// productArgs are the arguments of harnessly without its global flags, which the command takes out wherever they stand
// (hlcli.run): `harnessly issue --json update X` is an update. ok is false when the command cannot be told.
func productArgs(words []string) (args []string, json, ok bool) {
	for i := 0; i < len(words); i++ {
		switch w := words[i]; {
		case w == "--json":
			json = true
		case w == "-w" || w == "--workspace":
			i++
		case strings.HasPrefix(w, "--workspace="):
		default:
			args = append(args, w)
		}
	}
	// A variable among the first words could be the command that writes, or shift it there.
	return args, json, len(args) > 0 && known(args[:min(len(args), 3)])
}

// productHelp tells a call that only prints help or the version.
func productHelp(args []string) bool {
	switch args[0] {
	case "help", "-h", "--help", "version", "--version":
		return true
	}
	return len(args) == 2 && (args[1] == "--help" || args[1] == "-h") &&
		slices.Contains([]string{"dot", "metis", "issue", "issues", "page", "pages", "connector", "connectors", "connections", "widget"}, args[0])
}

// productRead tells harnessly's own commands that only read.
func productRead(args []string) bool {
	if productHelp(args) {
		return true
	}
	sub := ""
	if len(args) > 1 {
		sub = args[1]
	}
	switch args[0] {
	case "issues", "pages", "connections", "connectors":
		return true
	case "issue":
		return sub != "create" && sub != "update" && sub != "comment"
	case "page":
		return sub != "create" && sub != "update"
	case "connector":
		return sub == "read"
	case "widget":
		return widgetRead(args[1:])
	case "dot", "metis":
		switch sub {
		case "search", "chat-search":
			return true
		case "case", "cases":
			return len(args) == 2 || slices.Contains([]string{"list", "get", "focus", "questions", "missed", "help", "-h", "--help"}, args[2])
		}
	}
	return false
}

// widgetRead: UI checks take an inline literal only, never a URL, a file or render options.
func widgetRead(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "catalog":
		return len(args) == 1 || len(args) == 2 && widgetCatalogKey.MatchString(args[1])
	case "check":
		return len(args) == 2 && strings.HasPrefix(args[1], "{") && json.Valid([]byte(args[1]))
	}
	return false
}

var widgetCatalogKey = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")
