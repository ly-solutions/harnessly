package chatrole

import (
	"encoding/json"
	"strings"
	"testing"
)

// What the read step of Metis was refused although it changes nothing.
func TestReadStepAllowsHarmlessReads(t *testing.T) {
	for _, c := range []string{
		"harnessly --help", "harnessly help dot", "harnessly dot --help", "harnessly metis --help", "harnessly dot case --help",
		"harnessly dot case", "harnessly dot case list --all", "harnessly dot case get dw_1", "harnessly --json dot case get dw_1",
		"harnessly dot case get dw_1 --json | jq .title", "harnessly dot cases focus", "harnessly dot case questions", "harnessly dot case missed",
		"harnessly --json issue ABC-1", "harnessly issue ABC-1 --json", "harnessly -w ws1 issues pay",
		"git log -5", "git --no-pager log --oneline -5", "git -C /srv/app log --since='2 days ago'", "git -C \"$HOME/app\" status",
		"git log --format='%h | %an; %s' -5 | head -3", `git log --format="%h %s" --grep 'a|b'`, "git log -S'foo(' -- '*.go' *.md",
		"git log --all --oneline 2>/dev/null | grep -i pay", "GIT_PAGER=cat git show HEAD:a.go", "git diff --text HEAD~1",
		"git rev-list --count HEAD", "git merge-base HEAD origin/main", "git ls-tree HEAD", "git cat-file -p HEAD", "git stash list",
		"git for-each-ref --sort=-committerdate refs/heads", "git remote get-url origin", "git fetch origin main",
		"git log --outline-is-not-a-flag 2>&1", "cd /srv/app && git log -3", "grep -rn 'a > b; c' .", `rg "x \$y" --pretty`, "sort -t ',' -k2 a.csv",
		"sed -n '1,40p' 'my file.go'", "find . -name *.go", "find . -name '*.go' -newer a.go", "date -u +%F", "TZ=Europe/Moscow date '+%H:%M'",
		"date -d '2 days ago' +%F", "uniq -c a.txt", "[ -f go.mod ] && cat go.mod", "f=go.mod; cat $f", "cat < go.mod",
	} {
		if !ReadAllowed("Bash", c, nil) {
			t.Errorf("refused %q", c)
		}
	}
}

// The ways round the read step: each of these would write a file, run a program or change what the next command is.
func TestReadStepRefusesTheWaysRound(t *testing.T) {
	for _, c := range []string{
		// harnessly's own writes, and the global flags the command takes out wherever they stand
		"harnessly dot case merge a b", "harnessly dot case answer a yes", "harnessly dot case phase a done", "harnessly dot case mark a --kind deadline",
		"harnessly dot case undo a b", "harnessly dot case --json merge a b", "harnessly dot -w x case fact a text", "harnessly dot case $X a b",
		"harnessly dot memory apply", "harnessly dot rules add x", "harnessly dot questions answer a yes", "harnessly dot feedback up", "harnessly dot watch stop x",
		"harnessly dot card x", "harnessly dot", "harnessly metis case merge a b", "harnessly open --help", "harnessly dot --help report",
		"harnessly issue --json update ABC-1", "harnessly issue -w x comment ABC-1 hi", "harnessly issue --workspace=x update ABC-1",
		"harnessly --workspace x issue update ABC-1", "harnessly page --json create", `harnessly issue "update" ABC-1`, `harnessly issue up\date ABC-1`,
		"harnessly issue $'update' ABC-1", "harnessly issue $X ABC-1", "harnessly issue {update,ABC-1}", "harnessly connector --json act tg send",
		"harnessly secret list", "harnessly tab create -t claude-code", "harnessly connector read tg $(id)",
		// git: flags that write or run, by any name, and options that name a program
		"git log --output=x", "git log --outp=x", "git log '--output=x'", `git log "--out"put=x`, `git log --ou\tput=x`, "git log --output x",
		"git log \\\n--output=x", "git log $F", "git log {--output=x,}", "git log *", "git diff --ext-diff", "git diff --ext", "git show --textconv",
		"git cat-file --filters HEAD:a", "git grep -Osh x", "git grep -nOsh x", "git grep --open-files-in-pager=sh x", "git grep --op=sh x",
		"git -c core.pager=sh log", "git -c alias.log='!sh' log", "git --exec-path=/tmp log", "git -p log", "git --paginate log", "git --git-dir=/tmp/x log",
		"git --config-env=core.pager=X log", "GIT_EXTERNAL_DIFF=sh git diff", "GIT_SSH_COMMAND=sh git fetch", "PAGER=sh git log", "LD_PRELOAD=/tmp/x ls",
		"PATH=/tmp:$PATH git log", "PATH=/tmp; git log", "path=/tmp; git log", "f=--output=x; git log $f", "f='a --output=x'; git log $f",
		"git fetch --upload-pack=sh origin", "git fetch 'ext::sh -c id'", "git fetch origin main:main", "git fetch origin +main", "git remote -v update",
		"git remote add x y", "git remote get-url --all", "git stash", "git stash drop", "git stash list; git stash pop", "git worktree add x", "git reflog expire",
		"git tag v1", "git config user.name x", "git checkout .", "git push", "git commit -m x", "git branch --contains -D", "git branch x", "git",
		// the filters
		"sort -o a a", "sort '-o' a a", "sort $F a", "uniq a b", "uniq a*", "uniq -c a b", "tree -o x", "tree -ao x", "tree -RH . -L 1", "file -C -m x",
		"file --comp -m x", "date -s 2020-01-01", "date --set=2020-01-01", "date 01010000", "sed -i s/a/b/ x", "sed -n '1w x' a", "sed -n 1p -i a", "sed -n 1p *",
		"find . -delete", "find . '-delete'", `find . -del\ete`, "find . -fls x", "find . -okdir sh ;", "find . -rm", "find . {-delete,}", "find . -exec rm {} +", "find . $X",
		"rg --pre sh x", "rg --pre=sh x", "grep --filter='*:sh -c id' x", "grep --pager=sh x", "grep --view=sh x", "grep --save-config=x y", "grep {--pager=sh,} x",
		"printf -v PATH /tmp", "test -v 'a[$(id)]'", "[ 'a[$(id)]' -eq 0 ]",
		// the shell
		"ls > x", "ls >| x", "ls >>x", "ls 2>x", "ls &>x", "ls >&x", "ls <>x", "ls > /dev/nullx", "ls > '/dev/null'x", "cat <<E\nx\nE", "cat <(id)", "cat >(id)",
		"echo `id`", `echo "$(id)"`, `echo "` + "`id`" + `"`, "echo ${x:-$(id)}", "echo ${x@P}", "echo $((1))", "echo $[1]", "echo 'a", `echo "a`, "echo a\\",
		"ls & id", "ls;id", "ls\nid", "ls | sh", "ls || id", "(id)", "{ id; }", "if id; then ls; fi", "ls() { id; }; ls", "ls # '\nid\n'", "eval ls", "command id",
		"exec ls", "env ls", "xargs ls", "sudo ls", "alias ls=id", "export PATH=/tmp", "$X", "{id,x}", "! ls", "ls\x00id", "ls\rid", "git\u00a0log", "awk 1 x", "tee x", "./ls",
	} {
		if ReadAllowed("Bash", c, nil) {
			t.Errorf("let %q go", c)
		}
		if readLine(c, antigravityStep) {
			t.Errorf("Antigravity let %q go", c)
		}
	}
}

// Codex may give the words themselves: a quote in one of them is text, and hides nothing.
func TestWordsWithoutAShellAreNotReadAsALine(t *testing.T) {
	for _, tc := range []struct {
		words []string
		allow bool
	}{
		{[]string{"git", "log", "--format=%h; %s"}, true},
		{[]string{"bash", "-lc", "git log | head"}, true},
		{[]string{"git", "log", "'a", "--output=x", "b'"}, false},
		{[]string{"git", "log", "#", "--output=x"}, false},
		{[]string{"bash", "-x", "ls"}, false},
		{[]string{"bash", "ls"}, false},
	} {
		raw, _ := json.Marshal(map[string]any{"tool_name": "shell", "tool_input": map[string]any{"command": tc.words}})
		if got := strings.Contains(string(Answer(raw, Read)), `"allow"`); got != tc.allow {
			t.Errorf("%q: %t", tc.words, got)
		}
	}
}

// A call the hook lets go and the rules refuse ends a run on Antigravity.
func TestAntigravityHookStaysInsideTheWall(t *testing.T) {
	for c, want := range map[string]bool{
		"harnessly dot case get dw_1": true, "harnessly dot --help": true, "harnessly dot case list | head -5": true,
		"harnessly --json dot case get dw_1": false, "harnessly --json issue A-1": false, "harnessly --help": false, "harnessly dot case": false,
		"git log": false,
	} {
		if readLine(c, antigravityStep) != want {
			t.Errorf("%q should be allowed=%t", c, want)
		}
	}
}
