package design

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// The versions of a whole project (projectversions.go) in a library whose history is the store's revisions
// (revisions.go). A revision there is one change of one file, so a run of them is one point, as a snapshot of git is;
// and the store has to hold what lies here before anything is compared or put back, so the project is sent there first.

const (
	// storeScan is how many revisions of a project one look at its history reads: the most the store gives at once.
	storeScan = 500
	// storeLookPush is how long the list of versions waits for the last edits to reach the store.
	storeLookPush = 5 * time.Second
	// storeSettle is how long a restore waits for its own files to come into the store.
	storeSettle = 5 * time.Second
)

func storeUnreachable(err error) error {
	return historyErr(locale.Pick("The history is not reachable now: "+err.Error(), "История сейчас недоступна: "+err.Error()))
}

// versionRel is a revision's path under the project, false for what no version of the project holds.
func versionRel(project, file string) (string, bool) {
	rel, ok := strings.CutPrefix(file, project+"/")
	if !ok || rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") || OutsideVersions(rel) || !IsHistoryPath(rel) {
		return "", false
	}
	return rel, true
}

// pushProject sends what changed in the project to the store and waits for it, at most until ctx ends; nil where
// nothing sends (another runtime of the machine syncs the folder).
func (l *Library) pushProject(ctx context.Context, project string) error {
	p := l.storePusher()
	if p == nil {
		return nil
	}
	done := make(chan error, 1)
	safego.Go("design store push", func() { done <- p.PushProject(ctx, project) })
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// storePoints are the project's points, newest first: a run of revisions of one person on one machine, each within
// the quiet time of the next, is one point named by its newest revision. A revision the person named is always one, and
// so is what a restore made and what it went over (storeSteps): the editor steps back and forth by them. The sync sends
// a deletion without its author, so one goes with the changes beside it.
func (l *Library) storePoints(ctx context.Context, r Revisions, project string, limit float64, names map[string]string) ([]ProjectPoint, error) {
	revs, err := r.HistoryUnder(ctx, project+"/", storeScan)
	if err != nil {
		return nil, storeUnreachable(err)
	}
	n := min(max(int(limit), 1), 200)
	out := []ProjectPoint{}
	var last Revision
	for _, e := range revs {
		rel, ok := versionRel(project, e.Path)
		if !ok {
			continue
		}
		id := StoreRevID(e.Rev)
		same := len(out) > 0 && e.Machine == last.Machine && last.At-e.At <= historyQuiet.Milliseconds() &&
			(e.Author == last.Author || e.Author == "" || last.Author == "")
		if _, step := l.storeSteps.Load(project + "/" + id); step || names[id] != "" {
			same = false
		}
		if same {
			if last.Author == "" && e.Author != "" {
				p := &out[len(out)-1]
				p.Who, p.Auto = whoOfRevision(e), false
			} else if e.Author == "" {
				e.Author = last.Author
			}
			last = e
			continue
		}
		last = e
		if len(out) == n {
			break
		}
		out = append(out, ProjectPoint{ID: id, At: e.At, Who: whoOfRevision(e), Subject: rel, Name: names[id], Auto: e.Author == ""})
	}
	return out, nil
}

func whoOfRevision(e Revision) string { return strings.Trim(e.Author+" · "+e.Machine, " ·") }

// storeFiles are the project's files at a revision, by path under the project.
func storeFiles(ctx context.Context, r Revisions, project string, at int64) (map[string]Revision, error) {
	revs, err := r.Snapshot(ctx, project+"/", at)
	if err != nil {
		return nil, storeUnreachable(err)
	}
	out := make(map[string]Revision, len(revs))
	for _, e := range revs {
		if rel, ok := versionRel(project, e.Path); ok && !e.Deleted {
			out[rel] = e
		}
	}
	return out, nil
}

// storeNow is the project as it is now, sent to the store first: its newest revision and its files there.
func (l *Library) storeNow(ctx context.Context, r Revisions, project string) (int64, map[string]Revision, error) {
	if err := l.pushProject(ctx, project); err != nil {
		return 0, nil, storeUnreachable(err)
	}
	revs, err := r.HistoryUnder(ctx, project+"/", storeScan)
	if err != nil {
		return 0, nil, storeUnreachable(err)
	}
	if len(revs) == 0 {
		return 0, nil, historyErr(locale.Pick("The history has nothing saved yet", "В истории пока ничего не сохранено"))
	}
	head := revs[0].Rev
	for _, e := range revs {
		if _, ok := versionRel(project, e.Path); ok {
			head = e.Rev
			break
		}
	}
	files, err := storeFiles(ctx, r, project, head)
	return head, files, err
}

// storeThenNow is the project at revision at and as it is now.
func (l *Library) storeThenNow(ctx context.Context, r Revisions, project string, at int64) (head int64, then, now map[string]Revision, err error) {
	if head, now, err = l.storeNow(ctx, r, project); err != nil {
		return 0, nil, nil, err
	}
	if at > head {
		return 0, nil, nil, historyErr(locale.Pick("No such version in the history", "Такой версии нет в истории"))
	}
	if then, err = storeFiles(ctx, r, project, at); err != nil {
		return 0, nil, nil, err
	}
	if len(then) == 0 {
		return 0, nil, nil, historyErr(locale.Pick("The project did not exist in that version yet", "В этой версии проекта ещё не было"))
	}
	return head, then, now, nil
}

// changedPaths are the paths whose contents differ between two states, sorted.
func changedPaths(then, now map[string]Revision) []string {
	var out []string
	for rel, t := range then {
		if n, ok := now[rel]; !ok || n.Sha != t.Sha {
			out = append(out, rel)
		}
	}
	for rel := range now {
		if _, ok := then[rel]; !ok {
			out = append(out, rel)
		}
	}
	sort.Strings(out)
	return out
}

func storeKitPin(ctx context.Context, r Revisions, files map[string]Revision) *KitPin {
	e, ok := files[MetaDirname+"/"+MetaProjectFile]
	if !ok {
		return nil
	}
	data, err := r.Read(ctx, e.Sha)
	if err != nil {
		return nil
	}
	return kitPinIn(data)
}

func kitPinIn(meta []byte) *KitPin {
	raw, err := jsvalue.Parse(meta)
	if err != nil {
		return nil
	}
	o, ok := raw.(*jsvalue.Object)
	if !ok {
		return nil
	}
	return parseKitPin(get(o, kitPinKey))
}

// storeDiffProject is DiffProject over the store's revisions.
func (l *Library) storeDiffProject(r Revisions, project string, at int64) (ProjectDiff, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	_, then, now, err := l.storeThenNow(ctx, r, project, at)
	if err != nil {
		return ProjectDiff{}, err
	}
	d := ProjectDiff{Revision: StoreRevID(at), Boards: []ProjectChange{}, KitThen: storeKitPin(ctx, r, then), KitNow: storeKitPin(ctx, r, now)}
	for _, rel := range changedPaths(then, now) {
		_, board, ok := BoardOfPath(project + "/" + rel)
		if !ok {
			d.Other++
			continue
		}
		kind := "changed"
		if _, had := then[rel]; !had {
			kind = "added"
		} else if _, has := now[rel]; !has {
			kind = "removed"
		}
		d.Boards = append(d.Boards, ProjectChange{Path: strings.TrimPrefix(rel, ProjectDirname+"/"), Kind: kind, Board: board})
	}
	return d, nil
}

// plainPath is whether nothing on the way to a file under root is a link or a file; mk makes the folders missing.
func plainPath(root, rel string, mk bool) bool {
	dir := root
	parts := strings.Split(rel, "/")
	for _, name := range parts[:len(parts)-1] {
		next := filepath.Join(dir, name)
		if mk {
			_ = os.Mkdir(next, 0o777)
		}
		if _, err := os.Lstat(next); errors.Is(err, fs.ErrNotExist) && !mk {
			return true
		}
		if !isPlainFolder(dir, name) {
			return false
		}
		dir = next
	}
	return true
}

func errStillSaving() error {
	return historyErr(locale.Pick("The last changes are still being saved: try again in a few seconds", "Последние изменения ещё сохраняются: повторите через несколько секунд"))
}

// storeRestoreProject is RestoreProjectVersion over the store's revisions: the version's files are written over the
// folder and the sync's push makes them new revisions. Nothing is written until every file of the version is here and
// every file it goes over is known to be in the store.
func (l *Library) storeRestoreProject(r Revisions, project string, at int64) (Restored, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if !isPlainFolder(l.Root(), project) {
		return Restored{}, historyErr(locale.Pick("The project folder is not a plain folder: a version cannot be restored", "Папка проекта не обычная папка: вернуть версию нельзя"))
	}
	head, then, now, err := l.storeThenNow(ctx, r, project, at)
	if err != nil {
		return Restored{}, err
	}
	dir := filepath.Join(l.Root(), project)
	stage, err := os.MkdirTemp(l.cfg.DataDir, "design-restore-")
	if err != nil {
		return Restored{}, err
	}
	defer os.RemoveAll(stage)
	changed := changedPaths(then, now)
	// What lies here now, "" for no file: the project is written over only as long as it is that.
	here := make(map[string]string, len(changed))
	for _, rel := range changed {
		if !plainPath(dir, rel, false) {
			return Restored{}, historyErr(locale.Pick("The project folder is not a plain folder: a version cannot be restored", "Папка проекта не обычная папка: вернуть версию нельзя"))
		}
		want := then[rel].Sha
		cur, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Restored{}, err
		}
		if err == nil {
			here[rel] = sha256Hex(cur)
			if here[rel] != want && here[rel] != now[rel].Sha {
				return Restored{}, errStillSaving()
			}
		}
		if want == "" {
			continue
		}
		data, err := r.Read(ctx, want)
		if err != nil {
			return Restored{}, historyErr(locale.Pick("That version is not reachable now: "+err.Error(), "Эта версия сейчас недоступна: "+err.Error()))
		}
		if err := os.WriteFile(filepath.Join(stage, want), data, 0o600); err != nil {
			return Restored{}, err
		}
	}
	done := Restored{Revision: StoreRevID(head), Before: StoreRevID(head)}
	if len(changed) == 0 {
		return done, nil
	}
	// Bringing the version's files takes time, and an agent may have written meanwhile.
	for _, rel := range changed {
		cur, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Restored{}, err
		}
		if err == nil && sha256Hex(cur) != here[rel] || err != nil && here[rel] != "" {
			return Restored{}, errStillSaving()
		}
	}
	defer l.listing.invalidatePath(project)
	defer func() {
		l.storeSteps.Store(project+"/"+done.Before, true)
		l.storeSteps.Store(project+"/"+done.Revision, true)
	}()
	for _, rel := range changed {
		file := filepath.Join(dir, filepath.FromSlash(rel))
		t, had := then[rel]
		if !had {
			if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return Restored{}, err
			}
			continue
		}
		data, err := os.ReadFile(filepath.Join(stage, t.Sha))
		if err != nil {
			return Restored{}, err
		}
		if !plainPath(dir, rel, true) {
			return Restored{}, historyErr(locale.Pick("The project folder is not a plain folder: a version cannot be restored", "Папка проекта не обычная папка: вернуть версию нельзя"))
		}
		if _, err := writeIfChanged(file, data); err != nil {
			return Restored{}, err
		}
	}
	// The answer names the revision the restore made, so the editor knows its own step in the history. The files are
	// back already: a store that is slow or gone now only leaves the answer without it.
	for until := time.Now().Add(storeSettle); ; time.Sleep(200 * time.Millisecond) {
		rev, files, err := l.storeNow(ctx, r, project)
		if err != nil {
			l.warn("a restored project is not in the store yet", err)
			return done, nil
		}
		done.Revision = StoreRevID(rev)
		if len(changedPaths(then, files)) == 0 || time.Now().After(until) {
			return done, nil
		}
	}
}
