package preflight

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The person's start files may print: a greeting, Ubuntu's hint about sudo in a new home. It is not part of the PATH.
func TestShellPathLeavesOutWhatTheStartFilesPrint(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("no bash")
	}
	home := t.TempDir()
	profile := "echo 'To run a command as administrator, use \"sudo <command>\".'\necho\nexport PATH=/opt/first:/opt/second\n"
	if err := os.WriteFile(filepath.Join(home, ".bash_profile"), []byte(profile), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Checker{Shell: bash, Env: []string{"HOME=" + home, "PATH=" + os.Getenv("PATH")}}
	if got := c.ShellPath(); got != "/opt/first:/opt/second" {
		t.Fatalf("ShellPath() = %q", got)
	}
}
