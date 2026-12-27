package design

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func designArchive(t *testing.T, dir string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	if err := zw.AddFS(os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func projectExport(t *testing.T, l *Library, id string, format DeckExportFormat) string {
	t.Helper()
	exp, ok := DeckExporterOf(format)
	if !ok {
		t.Fatalf("no %s exporter", format)
	}
	out := filepath.Join(t.TempDir(), "project."+exp.Ext)
	if err := exp.Run(t.Context(), DeckExportRun{L: l, Artifact: id, Out: out, Progress: func(float64) {}}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDesignImportCanvasAndProjectZIP(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, ".DS_Store"), "metadata")
	writeFile(t, filepath.Join(dir, "__MACOSX", "misc"), "metadata")
	src := filepath.Join(dir, "Макет")
	for name, data := range map[string]string{
		"canvas.json": `{"v":3,"title":"Заказы","order":["Я.dc.html","Gone.dc.html","Я.dc.html","А.dc.html"],"boards":{
			"Я.dc.html":{"title":"Начало","w":1280,"h":720},"А.dc.html":{"title":"Конец","w":390,"h":844},"Gone.dc.html":{}}}`,
		"Я.dc.html":               `<script type="module" src="lib/data.mjs"></script>`,
		"А.dc.html":               `<script>src='lib/page.html?id=last&v=' + props.variant</script>`,
		"Extra.dc.html":           "extra",
		"_board-template.dc.html": "pattern",
		"lib/data.mjs":            `export default "` + strings.Repeat(" ", (32<<10)-20) + `uploads\/Фото.png"`,
		"uploads/Фото.png":        "photo",
		"screenshots/unused.png":  "unused",
		"lib/AGENTS.md":           "instructions",
		".claude/settings.json":   "{}",
		"CLAUDE.md":               "instructions",
		"old.key":                 "discard",
	} {
		writeFile(t, filepath.Join(src, name), data)
	}
	l := emptyLibrary(t)
	l.emitFn = func(string, string) {}
	api := &API{L: l, Session: func(*http.Request) bool { return true }}
	raw := designArchive(t, dir)
	for _, id := range []string{"maket", "maket-2"} {
		r := httptest.NewRequest(http.MethodPost, "/api/platform/design/library/import", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/x-zip-compressed")
		r.Header.Set("X-Design-Filename", EncodeURIComponent("dir/Макет.ZIP"))
		w := httptest.NewRecorder()
		writeAnswer(w, api.Import(r))
		var got struct {
			ID, Title string
			Boards    int
		}
		if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.ID != id || got.Title != "Заказы" || got.Boards != 3 {
			t.Fatalf("upload: %d %s", w.Code, w.Body)
		}
	}
	a := l.ReadArtifact("maket")
	if a == nil || len(a.Boards) != 3 || a.Boards[0].Title != "Начало" || a.Boards[0].Path != "Я.dc.html" ||
		a.Boards[0].W == nil || *a.Boards[0].W != 1280 || a.Boards[0].H == nil || *a.Boards[0].H != 720 ||
		a.Boards[1].Title != "Конец" || a.Boards[1].Path != "А.dc.html" || a.Boards[2].Title != "Extra" {
		t.Fatalf("listing: %+v", a)
	}
	out := projectExport(t, l, "maket", DeckExportZip)
	for _, c := range []struct{ id, input string }{{"folder", dir}, {"again", out}} {
		res, err := l.ImportProject(ImportOptions{ID: c.id, Source: c.input})
		if err != nil {
			t.Fatal(err)
		}
		b := l.ReadArtifact(res.ID)
		if b == nil || b.Title != a.Title || res.Boards != len(b.Boards) || !reflect.DeepEqual(b.Boards, a.Boards) {
			t.Fatalf("%s changed the listing: %+v", c.id, b)
		}
		if readFileT(t, filepath.Join(b.ProjectPath, "uploads", "Фото.png")) != "photo" {
			t.Fatalf("%s lost a module's image", c.id)
		}
		for _, name := range []string{"screenshots", ".claude", "CLAUDE.md", "lib/AGENTS.md", "old.key"} {
			if exists(filepath.Join(b.ProjectPath, name)) {
				t.Errorf("%s kept %s", c.id, name)
			}
		}
	}
}

func TestDesignImportWrapperKeepsTheCanvasLabelAndSize(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "lib", "page.html"), "<h1>Page</h1>")
	writeFile(t, filepath.Join(dir, "View.dc.html"), `<script>src = "lib/page.html?id=account&v=" + (props.variant ?? "Mobile") + "&m=1"</script>`)
	writeFile(t, filepath.Join(dir, canvasJSONName), `{"boards":{"View.dc.html":{"title":"Профиль","w":390,"h":844}}}`)
	l := emptyLibrary(t)
	if _, err := l.ImportProject(ImportOptions{ID: "wrapped", Source: dir}); err != nil {
		t.Fatal(err)
	}
	a := l.ReadArtifact("wrapped")
	if a == nil || len(a.Boards) != 1 || a.Boards[0].Path != "lib/page.html?id=account&v=Mobile&theme=dark&m=1" ||
		a.Boards[0].Title != "Профиль" || a.Boards[0].W == nil || *a.Boards[0].W != 390 {
		t.Fatalf("wrapper: %+v", a)
	}
}

func TestDesignImportLegacyBundleAndPack(t *testing.T) {
	l := emptyLibrary(t)
	if _, err := l.ImportProject(ImportOptions{ID: "legacy", Source: "testdata/history/project.zip"}); err != nil {
		t.Fatal(err)
	}
	before := l.ReadArtifact("legacy")
	if before == nil || len(before.Boards) != 5 {
		t.Fatalf("legacy listing: %+v", before)
	}
	archive := projectExport(t, l, "legacy", DeckExportBundle)
	target := emptyLibrary(t)
	if _, err := target.ImportProject(ImportOptions{ID: "copy", Source: archive}); err != nil {
		t.Fatal(err)
	}
	pack := exportPack(t, target, PackExportOptions{Projects: []string{"copy"}})
	other := emptyLibrary(t)
	result, err := other.PackImport(bytes.NewReader(pack), PackImportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Manifest == nil || len(result.Manifest.Projects) != 1 || result.Manifest.Projects[0].Title != before.Title {
		t.Fatal("pack preview lost the project title")
	}
	after := other.ReadArtifact("copy")
	if after == nil || before.Title != after.Title || !reflect.DeepEqual(before.Boards, after.Boards) || !after.HasSupport {
		t.Fatalf("after ZIP and pack: %+v, want %+v", after, before)
	}
}

func TestDesignImportWholeProjectKeepsSlideIdentity(t *testing.T) {
	l := testDeckLibrary(t)
	writeFile(t, filepath.Join(l.ProjectDir("demo"), "Second.dc.html"), "<h1>Two</h1>")
	writeFile(t, filepath.Join(l.ArtifactDir("demo"), ArtifactFile), `{"title":"Встреча","boards":[{"title":"Этап 1","path":"Second.dc.html","w":1280,"h":720},{"title":"Этап 2","path":"One.dc.html"}]}`)
	if m := l.MigrateProject("demo", false); m.Status != "migrated" {
		t.Fatal(m)
	}
	first := l.ReadModel("demo").Pages[0]
	writeFile(t, filepath.Join(l.ArtifactDir("demo"), DeckSettingsFile), string(deckJSON(DefaultDeckSettings())))
	writeFile(t, filepath.Join(l.ArtifactDir("demo"), DeckNotesDir, first.ID+".md"), "Строка 1\n\nСтрока 2")
	writeFile(t, filepath.Join(l.ProjectDir("demo"), "uploads", "note.png"), "attachment")
	writeFile(t, filepath.Join(l.ProjectDir("demo"), "AGENTS.md"), "instructions")
	writeFile(t, filepath.Join(l.ArtifactDir("demo"), ".owner.json"), "local")
	before, err := l.deckSlides("demo")
	if err != nil || len(before) != 2 || before[0].ID != first.ID || before[0].Notes == "" {
		t.Fatalf("source slides: %+v, %v", before, err)
	}
	out := projectExport(t, l, "demo", DeckExportBundle)
	files := unzipAll(t, []byte(readFileT(t, out)))
	if files["project/AGENTS.md"] != nil || files[".owner.json"] != nil {
		t.Fatal("local files leaked into the bundle")
	}
	target := emptyLibrary(t)
	r, err := target.ImportProject(ImportOptions{Source: out, ID: "restored"})
	if err != nil || r.Title != "Встреча" || r.Boards != 2 || !target.IsDeck("restored") {
		t.Fatalf("import: %+v, %v", r, err)
	}
	after, err := target.deckSlides("restored")
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("slides: %+v, want %+v (%v)", after, before, err)
	}
	if !exists(filepath.Join(r.Dir, ProjectDirname, "uploads", "note.png")) {
		t.Fatal("a bundle's attachment was pruned")
	}
}

func TestDesignImportRejectsIncompleteArchives(t *testing.T) {
	l := emptyLibrary(t)
	for _, bad := range []string{"duplicate", "checksum", "template", "ambiguous path"} {
		t.Run(bad, func(t *testing.T) {
			var b bytes.Buffer
			zw := zip.NewWriter(&b)
			add := func(name string) {
				w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write([]byte("payload")); err != nil {
					t.Fatal(err)
				}
			}
			if bad == "template" {
				add("_board-template.dc.html")
			} else {
				add("Page.dc.html")
			}
			switch bad {
			case "duplicate":
				add("Page.dc.html")
			case "ambiguous path":
				add("lib/../other.js")
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			raw := b.Bytes()
			if bad == "checksum" {
				raw[bytes.Index(raw, []byte("payload"))] ^= 1
			}
			in := filepath.Join(t.TempDir(), "broken.zip")
			writeFile(t, in, string(raw))
			_, err := l.ImportProject(ImportOptions{Source: in, ID: "broken"})
			var refusal *ImportError
			if !errors.As(err, &refusal) {
				t.Fatalf("expected a refusal, got %v", err)
			}
			if names, err := os.ReadDir(l.Root()); err != nil || len(names) != 0 {
				t.Fatalf("incomplete project or staging area: %v, %v", names, err)
			}
		})
	}
}

func TestDesignImportPPTXLineBreaks(t *testing.T) {
	l := readyLibrary(t, nil, nil)
	l.cfg.Offline = true
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "Доклад.dc.html"), layersHead+`
<div class="a" style="left:60px;top:50px;font-weight:700">Старт<br><br>После паузы<br>Финиш</div>
<div class="a" style="left:60px;top:320px;white-space:pre-line">Первая   строка

Цена 12&#8239;345</div>
<div class="a" style="left:60px;top:540px;font-family:monospace;width:5.5ch;hyphens:manual">пере&shy;нос</div>
<div class="a" style="left:600px;top:540px">без&shy;разрыва</div>
</body></html>`)
	in := filepath.Join(t.TempDir(), "slides.zip")
	writeFile(t, in, string(designArchive(t, dir)))
	if _, err := l.ImportProject(ImportOptions{ID: "slides", Source: in}); err != nil {
		t.Fatal(err)
	}
	out := projectExport(t, l, "slides", DeckExportPPTX)
	slide, _, _ := slidesOf(t, []byte(readFileT(t, out)), "1")
	lines := linesOf(slide)
	for _, want := range []string{"Старт||После паузы|Финиш", "Первая строка||Цена 12\u202f345", "пере-|нос", "безразрыва"} {
		if !slices.Contains(lines, want) {
			t.Errorf("missing %q in %q", want, lines)
		}
	}
	if !strings.Contains(slide, ` b="1"`) {
		t.Error("the heading lost its bold weight")
	}
	if strings.Contains(slide, `wrap="square"`) {
		t.Error("measured text would reflow in PowerPoint")
	}
}
