package design

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// A real project model, including data that does not belong in the public project-only ZIP.
func portableFixture(t *testing.T) (*Library, string) {
	t.Helper()
	l := emptyLibrary(t)
	src := "Исходник №1.zip"
	root := l.ArtifactDir("example")
	writeFile(t, filepath.Join(root, ArtifactFile), `{"v":1,"importedAt":"2026-03-01T10:00:00Z","extension":{"mode":"review"}}`)
	if _, err := l.writeProjectMeta("example", ProjectMeta{Title: "Отчёт 日本", Source: &src, CanvasKey: "demoCanvas", Release: LegacyRelease}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, DeckSettingsFile), string(deckJSON(DefaultDeckSettings())))
	var first string
	for i, file := range []string{"Я.dc.html", "А.dc.html"} {
		id := NewPageID()
		order := float64(i + 1)
		w, h := 1280, 720
		route := "/slides/" + id
		page := Page{ID: id, Title: "Слайд " + BoardTitleOf(file), File: file, Order: &order, Route: &route, W: &w, H: &h, Widths: []int{390, 1280}}
		if _, err := l.writePage("example", page); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(root, ProjectDirname, file), `<img src="uploads/Кафе..東京 №1.png">`)
		if i == 0 {
			first = id
			writeFile(t, l.notesFile("example", id), "Доклад <1> & план\n\nПауза\n")
			writeFile(t, l.rawNotesFile("example", id), "Сырая диктовка\r\n")
			writeFile(t, filepath.Join(root, DeckCommentsDir, id+".json"), `{"page":"`+id+`","text":"Тест"}`)
		}
	}
	writeFile(t, filepath.Join(root, ProjectDirname, "uploads", "Кафе..東京 №1.png"), string(tinyPNG))
	if _, err := l.WriteDerived("example"); err != nil {
		t.Fatal(err)
	}
	return l, first
}

func TestSinopiaPortableWholeZIPThenPack(t *testing.T) {
	l, first := portableFixture(t)
	index := filepath.Join(l.ArtifactDir("example"), ArtifactFile)
	writeFile(t, index, "  "+readFileT(t, index))
	base := contentOf(t, l, "example")
	before, err := l.deckSlides("example")
	if err != nil || len(before) != 2 || before[0].ID != first || before[0].Notes != "Доклад <1> & план\n\nПауза" {
		t.Fatalf("source slides: %+v, %v", before, err)
	}
	plain := unzipAll(t, []byte(readFileT(t, projectExport(t, l, "example", DeckExportZip))))
	if !bytes.Equal(plain["uploads/Кафе..東京 №1.png"], tinyPNG) {
		t.Fatal("project-only ZIP lost the image")
	}
	for name := range plain {
		if strings.HasPrefix(name, "meta/") || name == ArtifactFile {
			t.Fatalf("project-only ZIP includes %s", name)
		}
	}
	whole := projectExport(t, l, "example", DeckExportBundle)
	staged := emptyLibrary(t)
	res, err := staged.ImportProject(ImportOptions{ID: "copy", Source: whole})
	if err != nil || res.Title != "Отчёт 日本" || res.Boards != 2 {
		t.Fatalf("ZIP: %+v, %v", res, err)
	}
	if !sameMap(base, contentOf(t, staged, "copy")) {
		t.Fatal("ZIP changed project metadata, notes or assets")
	}

	pack := exportPack(t, staged, PackExportOptions{Projects: []string{"copy"}})
	other := emptyLibrary(t)
	other.emitFn = func(string, string) {}
	for _, dry := range []bool{true, false} {
		got, err := other.PackImport(bytes.NewReader(pack), PackImportOptions{DryRun: dry})
		if err != nil || !got.Changed || len(got.Projects) != 1 || got.Projects[0].As != "copy" {
			t.Fatalf("pack dry=%v: %+v %v", dry, got.Projects, err)
		}
		if dry && exists(other.ArtifactDir("copy")) {
			t.Fatal("preview installed the project")
		}
	}
	if !sameMap(base, contentOf(t, other, "copy")) {
		t.Fatal("pack lost project bytes")
	}
	after, err := other.deckSlides("copy")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("restored slides: %+v %v", after, err)
	}
	if xml := notesXML(after[0].Notes, "ru-RU"); !strings.Contains(xml, "Доклад &lt;1&gt; &amp; план") || strings.Count(xml, "<a:p>") != 3 {
		t.Fatal("speaker note structure lost")
	}
}

func TestSinopiaPortableMissingPage(t *testing.T) {
	src, first := portableFixture(t)
	missing := filepath.Join(src.pagesDir("example"), first+".json")
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	target := emptyLibrary(t)
	if _, err := target.ImportProject(ImportOptions{ID: "copy", Source: projectExport(t, src, "example", DeckExportBundle)}); err != nil {
		t.Fatal(err)
	}
	model := target.ReadModel("copy")
	if model == nil || len(model.Pages) != 2 || model.Pages[0].ID != first || model.Pages[0].Route == nil ||
		*model.Pages[0].Route != "/slides/"+first || model.Pages[0].W == nil || *model.Pages[0].W != 1280 || len(model.Pages[0].Widths) != 2 {
		t.Fatalf("restored: %+v", model)
	}
	slides := target.DeckSlides("copy")
	if len(slides) != 2 || !slides[0].Voice || slides[0].Notes != "Доклад <1> & план\n\nПауза" {
		t.Fatalf("speaker notes: %+v", slides)
	}
	if exists(missing) {
		t.Fatal("the import changed the source")
	}
	// An unrelated canvas must never cause the note to attach to a different page.
	writeFile(t, filepath.Join(src.ProjectDir("example"), canvasJSONName), `{"boards":{}}`)
	_, err := target.ImportProject(ImportOptions{ID: "mismatch", Source: projectExport(t, src, "example", DeckExportBundle)})
	var refusal *ImportError
	if !errors.As(err, &refusal) || exists(target.ArtifactDir("mismatch")) {
		t.Fatalf("ambiguous restoration: %v", err)
	}
}

func TestSinopiaPortableIncompleteLibrary(t *testing.T) {
	src, _ := portableFixture(t)
	pack := exportPack(t, src, PackExportOptions{Projects: []string{"example"}})
	target := emptyLibrary(t)
	target.emitFn = func(string, string) {}
	writeFile(t, filepath.Join(target.Root(), packOrigins), "null")
	writeFile(t, target.ArtifactDir("example"), "unrelated file")
	restore := func(want string) {
		t.Helper()
		got, err := target.PackImport(bytes.NewReader(pack), PackImportOptions{})
		if err != nil || len(got.Projects) != 1 || got.Projects[0].As != want || got.Projects[0].Status != "renamed" || target.ReadModel(want) == nil {
			t.Fatalf("restore %s: %+v %v", want, got.Projects, err)
		}
	}
	restore("example-2")
	if err := os.Rename(target.ProjectDir("example-2"), filepath.Join(target.Root(), ".detached")); err != nil {
		t.Fatal(err)
	}
	restore("example-3")
	if readFileT(t, target.ArtifactDir("example")) != "unrelated file" || !target.HasMeta("example-2") {
		t.Fatal("a damaged copy was overwritten")
	}
	writeFile(t, filepath.Join(target.ProjectDir("example-3"), "Я.dc.html"), "local edit")
	again, err := target.PackImport(bytes.NewReader(pack), PackImportOptions{})
	if err != nil || again.Changed || len(again.Projects) != 1 || again.Projects[0].As != "example-3" {
		t.Fatalf("repeat import: %+v %v", again.Projects, err)
	}
}

func TestSinopiaPortableRejectsTruncatedGzip(t *testing.T) {
	src, _ := portableFixture(t)
	pack := exportPack(t, src, PackExportOptions{Projects: []string{"example"}})
	target := emptyLibrary(t)
	target.emitFn = func(string, string) {}
	if _, err := target.PackImport(bytes.NewReader(pack[:len(pack)-4]), PackImportOptions{}); err == nil || exists(target.ArtifactDir("example")) {
		t.Fatalf("truncated stream installed: %v", err)
	}
}

func TestSinopiaPortableStaleCanvasOrder(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, canvasJSONName), `{"boards":{"А.dc.html":{"title":"Финал","w":375,"h":720},"Я.dc.html":{"title":"Старт"}},"order":["Gone.dc.html","Я.dc.html"]}`)
	for _, file := range []string{"Я.dc.html", "А.dc.html"} {
		writeFile(t, filepath.Join(dir, file), "<p>fixture</p>")
	}
	l := emptyLibrary(t)
	if _, err := l.ImportProject(ImportOptions{ID: "example", Source: dir}); err != nil {
		t.Fatal(err)
	}
	a := l.ReadArtifact("example")
	if a == nil || len(a.Boards) != 2 || a.Boards[0].Title != "Старт" || a.Boards[1].Title != "Финал" || a.Boards[1].W == nil || *a.Boards[1].W != 375 {
		t.Fatalf("canvas: %+v", a)
	}
}

func TestSinopiaPortableMissingProjectRecord(t *testing.T) {
	l, first := portableFixture(t)
	for _, file := range []string{filepath.Join(l.MetaDir("example"), MetaProjectFile), filepath.Join(l.pagesDir("example"), first+".json")} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	target := emptyLibrary(t)
	res, err := target.ImportProject(ImportOptions{ID: "recovered", Source: projectExport(t, l, "example", DeckExportBundle)})
	if err != nil {
		t.Fatal(err)
	}
	m := target.ReadModel(res.ID)
	if m == nil || m.Meta.CanvasKey != "demoCanvas" || m.Meta.Source == nil || *m.Meta.Source != "Исходник №1.zip" || len(m.Pages) != 2 || m.Pages[0].ID != first {
		t.Fatalf("recovered project: %+v", m)
	}
}
