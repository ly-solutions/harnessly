package design

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// A stale order can name a deleted board and miss a recently added one. Keep explicit positions first,
// then take labels and sizes of unlisted boards in document order. importBoards checks the actual files.
func importCanvas(index *jsvalue.Object) ([]CanvasBoard, *string) {
	if order := index.Array("order"); order != nil {
		keys := index.Object("boards").Keys()
		index = index.Copy()
		index.Set("order", append(append([]any{}, order...), jsvalue.StringArray(keys)...))
	}
	return ParseCanvasJSON(index)
}

func incompleteBundle() error {
	return importErr(locale.Pick("The project has incomplete page records or missing board files. Export the whole project again.",
		"В проекте повреждены записи страниц или отсутствуют файлы досок. Повторите экспорт всего проекта."))
}

// importBundleModel works in the private staging directory. Never rewrite a healthy project or page
// record just because the download has a new name. The source library is never changed.
func (l *Library) importBundleModel(id, title string, project, artifact, canvas *jsvalue.Object) (*ProjectModel, error) {
	if project == nil {
		// A generated canvas names the metadata folder and the key used by its originating runtime.
		key := ""
		for _, k := range canvas.Keys() {
			if canvasKeyRe.MatchString(k) && canvas.Object(k).String("source") == MetaDirname+"/" && len(canvas.Object(k).Array("pages")) > 0 {
				if key != "" {
					return nil, incompleteBundle()
				}
				key = k
			}
		}
		if !isRealDir(l.pagesDir(id)) && (key == "" || !isRealDir(l.deckFile(id, DeckNotesDir))) {
			return nil, nil // a legacy bundle without a page model
		}
		meta := ProjectMeta{Title: title, Source: metaText(get(artifact, "source"), 300), CanvasKey: key}
		if release := canvas.Object(key).String("release"); IsReleaseID(release) {
			meta.Release = release
		}
		if at := artifact.String("importedAt"); parseCreated(at) > 0 {
			meta.CreatedAt = at
		}
		if _, err := l.writeProjectMeta(id, meta); err != nil {
			return nil, err
		}
	} else if project.String("title") != title {
		project.Set("title", title)
		if _, err := writeIfChanged(filepath.Join(l.MetaDir(id), MetaProjectFile), append(jsvalue.Stringify(project, "  "), '\n')); err != nil {
			return nil, err
		}
	}
	m := l.ReadModel(id)
	if m == nil {
		return nil, incompleteBundle()
	}
	// The normal listing tolerates a partially synced library. During import, silently discarding
	// such pages would leave speaker notes and comments attached to ids no longer shown.
	files := map[string]string{}
	for _, p := range m.Pages {
		if !isRealFile(filepath.Join(l.ProjectDir(id), pageFileOf(p.File))) {
			return nil, incompleteBundle()
		}
		files[p.File] = p.ID
	}
	entries, err := os.ReadDir(l.pagesDir(id))
	if err != nil && !os.IsNotExist(err) {
		return nil, incompleteBundle()
	}
	for _, e := range entries {
		if pid, ok := strings.CutSuffix(e.Name(), ".json"); ok && IsPageID(pid) {
			if _, ok := m.Page(pid); !ok {
				return nil, incompleteBundle()
			}
		}
	}

	// Only reconstruct a missing page when both generated indexes agree on its id and file.
	// Use the original id so notes, dictations, comments and links still refer to the same slide.
	summaries := map[string]*jsvalue.Object{}
	for _, v := range canvas.Object(l.canvasKeyOf(m)).Array("pages") {
		if p, ok := v.(*jsvalue.Object); ok && IsPageID(p.String("id")) {
			summaries[p.String("id")] = p
		}
	}
	for pos, raw := range artifact.Array("boards") {
		b, ok := raw.(*jsvalue.Object)
		if !ok {
			continue
		}
		pid := b.String("id")
		if !IsPageID(pid) {
			continue
		}
		if _, ok := m.Page(pid); ok {
			continue
		}
		file := ParseBoardPath(get(b, "path"))
		summary := summaries[pid]
		if file == "" || summary == nil || summary.String("file") != file || files[file] != "" ||
			!isRealFile(filepath.Join(l.ProjectDir(id), pageFileOf(file))) {
			if isRealFile(l.notesFile(id, pid)) || isRealFile(l.rawNotesFile(id, pid)) {
				return nil, incompleteBundle()
			}
			continue
		}
		if len(m.Pages) >= LimitBoards {
			return nil, incompleteBundle()
		}
		p, ok := parsePage(summary, pid+".json")
		if !ok {
			return nil, incompleteBundle()
		}
		order := float64(pos + 1)
		p.Order = &order
		p.W, p.H = metaSize(get(b, "w")), metaSize(get(b, "h"))
		p.DefaultDevice = pageDeviceOf(b)
		if canvas.Object("boards").Object(file).String("expand") == "fill" {
			fill := "fill"
			p.Expand = &fill
		}
		if _, err := l.writePage(id, p); err != nil {
			return nil, err
		}
		files[file] = pid
		m.Pages = append(m.Pages, p)
	}
	sortPages(m.Pages)
	return m, nil
}
