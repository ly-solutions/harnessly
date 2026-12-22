package basepkg

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Own tools: the items the runtime can put into its own folder when no root service installs the system part here. They
// are the publishers' own builds, pinned by SHA-256, and need no root: the person is asked for nothing.

// OwnFile is a publisher's build of an item for one system.
type OwnFile struct{ URL, SHA256 string }

// OwnTool is an item as its publisher builds it.
type OwnTool struct {
	Version string
	// Files by GOOS/GOARCH.
	Files map[string]OwnFile
	// Bin is the program itself: a path inside the archive without its top folder, or the name the plain file gets.
	Bin string
	// Plain: the file is the program, not a tar.gz.
	Plain bool
	// Node: Bin is node, and what goes on PATH is npm and npx of the same archive.
	Node bool
}

const (
	nodeAt = "https://nodejs.org/dist/v24.24.0/node-v24.24.0-"
	rgAt   = "https://github.com/BurntSushi/ripgrep/releases/download/16.0.0/ripgrep-16.0.0-"
	jqAt   = "https://github.com/jqlang/jq/releases/download/jq-1.8.2/jq-"
)

// OwnTools are the items the runtime brings itself. A new version here replaces the installed one on every machine.
var OwnTools = map[string]OwnTool{
	"node": {Version: "24.24.0", Bin: "bin/node", Node: true, Files: map[string]OwnFile{
		"linux/amd64":  {nodeAt + "linux-x64.tar.gz", "dde10a3a9dc4b3a942ecd0aef322dd9ed3ad869eebe7988cfba8101efd6ea937"},
		"linux/arm64":  {nodeAt + "linux-arm64.tar.gz", "b6f6681e3560e4d61ffbcd6686e25640624276f4b6b28015647bbeee0fb9a5a8"},
		"darwin/amd64": {nodeAt + "darwin-x64.tar.gz", "584e8ea7a28ae61bd74d550c23883026b6febf7c0def35588a0ff62128875272"},
		"darwin/arm64": {nodeAt + "darwin-arm64.tar.gz", "a729e07b7a04780eaf657544ab0a6d6c25a64a06f835cbc4caf50d9fe4126e14"},
	}},
	"ripgrep": {Version: "16.0.0", Bin: "rg", Files: map[string]OwnFile{
		"linux/amd64":  {rgAt + "x86_64-unknown-linux-musl.tar.gz", "54268ab4643c00a290a29b0086066d64b3f56236dd805ec64629a86f9bd29fd0"},
		"linux/arm64":  {rgAt + "aarch64-unknown-linux-musl.tar.gz", "374f1886be881e8e8683d7107278f7af1b6017fda75eb97de71f5783f42b0110"},
		"darwin/amd64": {rgAt + "x86_64-apple-darwin.tar.gz", "aa9183b0e0bfac03c5818895ad18b75001c402d230063898abfe5a58cd413caa"},
		"darwin/arm64": {rgAt + "aarch64-apple-darwin.tar.gz", "5a145656d5067144001bfce6648767fd3254599aa736f1ffdb7fb907760b8ca1"},
	}},
	"jq": {Version: "1.8.2", Bin: "jq", Plain: true, Files: map[string]OwnFile{
		"linux/amd64":  {jqAt + "linux-amd64", "b1c22172dd303f3be49e935aa56aa48a8b7a46e0bc838b4997d3bb451495870f"},
		"linux/arm64":  {jqAt + "linux-arm64", "8b85c817833814ddca00a144c33705546355afccf0cf39b188f3cdb48b852309"},
		"darwin/amd64": {jqAt + "macos-amd64", "e94b266e3c26690550006abe63152b782280f4e14374accdf04cbde844f00bc0"},
		"darwin/arm64": {jqAt + "macos-arm64", "2d75340ba57a4b4b4c8708a21c2dc8e958a48aaa8bba13b27f77f6e4c0eca07e"},
	}},
}

// OwnDir is the runtime's folder of own tools and OwnBin what goes on PATH, after everything of the machine's.
func OwnDir(dataDir string) string { return filepath.Join(dataDir, "own-tools") }
func OwnBin(dataDir string) string { return filepath.Join(OwnDir(dataDir), "bin") }

// Own installs the own tools into Dir.
type Own struct {
	Dir string
	// System is GOOS/GOARCH.
	System string
	Tools  map[string]OwnTool
	// Client fetches; proxy is "" for the direct way.
	Client func(proxy string) *http.Client
	// Free is the free disk at Dir.
	Free func() (uint64, error)
}

// Can says the item has a build for this system.
func (o Own) Can(id string) bool {
	_, ok := o.Tools[id].Files[o.System]
	return ok
}

func (o Own) home(id string) string { return filepath.Join(o.Dir, id+"-"+o.Tools[id].Version) }

func (o Own) names(id string) []string {
	if o.Tools[id].Node {
		return []string{"npm", "npx", "node"}
	}
	return []string{path.Base(o.Tools[id].Bin)}
}

// Old says the item is here from this folder, but not in the version of the list.
func (o Own) Old(id string) bool {
	if !o.Can(id) {
		return false
	}
	name := filepath.Join(o.Dir, "bin", o.names(id)[0])
	if _, err := os.Stat(name); err != nil {
		return false
	}
	_, err := os.Stat(o.home(id))
	return err != nil
}

// Install brings one item: fetch, check the sum, unpack aside, start it once, and only then put it on PATH. An item
// that fails leaves what was there before.
func (o Own) Install(ctx context.Context, id, proxy string) ItemState {
	it, _ := ByID(id)
	st := ItemState{ID: id}
	f, ok := o.Tools[id].Files[o.System]
	if !ok {
		st.Status = Missing
		return st
	}
	if free, err := o.Free(); err == nil && free < uint64(it.SizeMB)<<20+freeAfter {
		st.Status, st.Message = WaitingDisk, fmt.Sprintf("нужно %d МБ и ещё 2 ГиБ свободных", it.SizeMB)
		return st
	}
	err := o.install(ctx, id, f, proxy)
	var away *unreachable
	switch {
	case err == nil:
		st.Status = OK
	case errors.As(err, &away):
		st.Status, st.Host = NoAccess, away.host
		st.Message = "нет доступа к " + away.host + " — без этого " + it.Without
	default:
		st.Status, st.Message = Failed, lastLine(err.Error())
	}
	return st
}

func (o Own) install(ctx context.Context, id string, f OwnFile, proxy string) error {
	if err := os.MkdirAll(filepath.Join(o.Dir, "bin"), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(o.Dir, ".new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "download")
	err = o.fetch(ctx, f, file, "")
	var away *unreachable
	if proxy != "" && errors.As(err, &away) {
		err = o.fetch(ctx, f, file, proxy)
	}
	if err != nil {
		return err
	}
	tool, tree := o.Tools[id], filepath.Join(tmp, "tree")
	if tool.Plain {
		if err := os.Mkdir(tree, 0o755); err != nil {
			return err
		}
		if err := os.Rename(file, filepath.Join(tree, tool.Bin)); err != nil {
			return err
		}
		if err := os.Chmod(filepath.Join(tree, tool.Bin), 0o755); err != nil {
			return err
		}
	} else if err := untar(file, tree); err != nil {
		return err
	}
	if tool.Node {
		// `npm install -g` goes to the person's ~/.local, which their shells have on PATH; their own .npmrc wins.
		if err := os.WriteFile(filepath.Join(tree, npmHome, "npmrc"), []byte("prefix=${HOME}/.local\n"), 0o644); err != nil {
			return err
		}
	}
	// A build this system cannot start (an old glibc) must not reach PATH.
	probe, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(probe, filepath.Join(tree, filepath.FromSlash(tool.Bin)), "--version").CombinedOutput(); err != nil {
		return fmt.Errorf("скачалось, но не запускается: %s %w", lastLine(string(out)), err)
	}
	before, _ := filepath.Glob(filepath.Join(o.Dir, id+"-*"))
	home := o.home(id)
	if err := os.RemoveAll(home); err != nil {
		return err
	}
	if err := os.Rename(tree, home); err != nil {
		return err
	}
	for _, name := range o.names(id) {
		if err := os.WriteFile(filepath.Join(tmp, name), []byte(launcher(home, tool, name)), 0o755); err != nil {
			return err
		}
		if err := os.Rename(filepath.Join(tmp, name), filepath.Join(o.Dir, "bin", name)); err != nil {
			return err
		}
	}
	for _, old := range before {
		if old != home {
			_ = os.RemoveAll(old)
		}
	}
	return nil
}

const npmHome = "lib/node_modules/npm"

// launcher starts the tool from its folder. npm runs on its own node: the machine's may be too old for it.
func launcher(home string, t OwnTool, name string) string {
	q := func(p string) string {
		return "'" + strings.ReplaceAll(filepath.Join(home, filepath.FromSlash(p)), "'", `'\''`) + "'"
	}
	line := q(t.Bin)
	if name == "npm" || name == "npx" {
		line += " " + q(npmHome+"/bin/"+name+"-cli.js")
	}
	return "#!/bin/sh\n# Installed by harnessly (own-tools).\nexec " + line + " \"$@\"\n"
}

// unreachable is a download the network did not let through.
type unreachable struct {
	host string
	err  error
}

func (u *unreachable) Error() string { return u.host + ": " + u.err.Error() }
func (u *unreachable) Unwrap() error { return u.err }

// maxOwn is more than any of the files.
const maxOwn = 300 << 20

func (o Own) fetch(ctx context.Context, f OwnFile, dest, proxy string) error {
	u, err := url.Parse(f.URL)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
	if err != nil {
		return err
	}
	resp, err := o.Client(proxy).Do(req)
	if err != nil {
		host := u.Hostname()
		var ue *url.Error
		if errors.As(err, &ue) {
			// A redirect may lead to another host, and that one is what is closed.
			if at, perr := url.Parse(ue.URL); perr == nil && at.Hostname() != "" {
				host = at.Hostname()
			}
		}
		return &unreachable{host, err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &unreachable{resp.Request.URL.Hostname(), errors.New(resp.Status)}
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, maxOwn))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return &unreachable{resp.Request.URL.Hostname(), err}
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != f.SHA256 {
		return fmt.Errorf("%s: контрольная сумма не совпала, файл не поставлен", u.Hostname())
	}
	return nil
}

// untar unpacks a tar.gz without its top folder. Links are left out (none of the tools needs one), and so are node's C
// headers; a name that leaves the folder is refused by os.Root.
func untar(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, name, ok := strings.Cut(h.Name, "/")
		if !ok || name == "" || h.Typeflag != tar.TypeReg || strings.HasPrefix(name, "include/") {
			continue
		}
		if err := root.MkdirAll(path.Dir(name), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if h.FileInfo().Mode()&0o100 != 0 {
			mode = 0o755
		}
		w, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, tr)
		if cerr := w.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}

// OwnClient goes by the environment's proxy, or through the one the person named.
func OwnClient(proxy string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxy != "" {
		if u, err := url.Parse(proxy); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &http.Client{Transport: tr}
}

// LookPast finds a program on pathList like exec.LookPath, passing over harnessly's own launchers (marker): such a
// launcher only starts the real tool and is not it.
func LookPast(pathList, marker string) func(string) (string, error) {
	return func(name string) (string, error) {
		for _, dir := range filepath.SplitList(pathList) {
			if !filepath.IsAbs(dir) {
				continue
			}
			p := filepath.Join(dir, name)
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() || st.Mode()&0o111 == 0 {
				continue
			}
			if st.Size() < 4096 {
				if b, err := os.ReadFile(p); err == nil && bytes.HasPrefix(b, []byte("#!")) && bytes.Contains(b, []byte(marker)) {
					continue
				}
			}
			return p, nil
		}
		return "", exec.ErrNotFound
	}
}
