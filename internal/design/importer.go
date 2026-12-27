package design

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// Importing an export of the design tool (a zip, or a project folder) into the library: unpacked aside, attachments no
// board refers to dropped, anything an agent could take for its own instructions removed, artifact.json written, and
// the whole folder renamed into place, so a failed import leaves nothing half-done.

// ImportError is a refusal worded for the person; Conflict when the id is taken (the caller may pick another).
type ImportError struct {
	Msg      string
	Conflict bool
}

func (e *ImportError) Error() string { return e.Msg }

func importErr(msg string) error { return &ImportError{Msg: msg} }

func importConflict(id string) error {
	return &ImportError{Msg: locale.Pick("Design \""+id+"\" already exists", "Макет «"+id+"» уже есть"), Conflict: true}
}

var (
	attachmentDirs = []string{"uploads", "screenshots"}
	textExt        = map[string]bool{".html": true, ".htm": true, ".js": true, ".jsx": true, ".mjs": true, ".ts": true, ".tsx": true, ".svg": true, ".css": true, ".json": true}
	// translit turns a Russian project name into a Latin library id. It is input handling, not display text: a design
	// exported under a Russian name must still get an id, whatever language the runtime speaks.
	translit = map[rune]string{
		'а': "a", 'б': "b", 'в': "v", 'г': "g", 'д': "d", 'е': "e", 'ё': "e", 'ж': "zh", 'з': "z", 'и': "i", 'й': "y", 'к': "k", 'л': "l", 'м': "m", 'н': "n", 'о': "o",
		'п': "p", 'р': "r", 'с': "s", 'т': "t", 'у': "u", 'ф': "f", 'х': "h", 'ц': "ts", 'ч': "ch", 'ш': "sh", 'щ': "sch", 'ъ': "", 'ы': "y", 'ь': "", 'э': "e", 'ю': "yu", 'я': "ya",
	}
	zipSuffix     = regexp.MustCompile(`(?i)\.zip$`)
	nonSlug       = regexp.MustCompile(`[^a-z0-9]+`)
	trailingDash  = regexp.MustCompile(`-+$`)
	unzipTotalRe  = regexp.MustCompile(`^(\d+)\s+(\d+)\s+files?$`)
	agentFileName = regexp.MustCompile(`(?i)^(claude|agents?|gemini|copilot)[\w.-]*\.mdx?$`)
)

// SlugifyArtifactID is an id from a file or project name: transliterated, lower case, dashes; -2, -3… when taken.
func SlugifyArtifactID(name string, taken map[string]bool) string {
	var b strings.Builder
	for _, c := range zipSuffix.ReplaceAllString(jsLower(norm.NFC.String(name)), "") {
		if t, ok := translit[c]; ok {
			b.WriteString(t)
		} else {
			b.WriteRune(c)
		}
	}
	s := edgeDashes.ReplaceAllString(nonSlug.ReplaceAllString(b.String(), "-"), "")
	if len(s) > 48 {
		s = s[:48]
	}
	s = trailingDash.ReplaceAllString(s, "")
	if s == "" {
		s = "design"
	}
	if !taken[s] {
		return s
	}
	for n := 2; ; n++ {
		if c := s + "-" + strconv.Itoa(n); !taken[c] {
			return c
		}
	}
}

// jsLower is toLowerCase where it differs from Go's: İ lowers to i with a combining dot.
func jsLower(s string) string { return strings.ToLower(strings.ReplaceAll(s, "\u0130", "i\u0307")) }

// ParseUnzipListing is the total unpacked bytes and entries from `unzip -l`'s last line; ok false when it is not a
// listing unzip could make.
func ParseUnzipListing(listing string) (bytes, entries int64, ok bool) {
	lines := strings.Split(jscompat.Trim(listing), "\n")
	last := jscompat.Trim(lines[len(lines)-1])
	m := unzipTotalRe.FindStringSubmatch(last)
	if m == nil {
		return 0, 0, false
	}
	b, _ := strconv.ParseFloat(m[1], 64)
	e, _ := strconv.ParseFloat(m[2], 64)
	return int64(b), int64(e), true
}

func importTooLarge() error {
	return importErr(locale.Pick("The archive is too large: over a gigabyte or twenty thousand files", "Архив слишком большой: больше гигабайта или двадцати тысяч файлов"))
}

func importDamaged() error {
	return importErr(locale.Pick("The archive could not be unpacked: it is damaged or encrypted", "Архив не распаковался: он повреждён или зашифрован"))
}

// A project archive has UTF-8 paths, just like the ZIP written by the library. Don't let a system unzip
// reinterpret them in the host locale or install half a project after a warning.
func unpack(archive, into string) error {
	zr, err := zip.OpenReader(archive)
	if zr != nil {
		defer zr.Close()
	}
	if err != nil {
		return importErr(locale.Pick("This is not a project zip archive", "Это не zip-архив проекта"))
	}
	if len(zr.File) > LimitEntries {
		return importTooLarge()
	}
	left := uint64(LimitUnpackedBytes)
	for _, f := range zr.File {
		if f.UncompressedSize64 > left {
			return importTooLarge()
		}
		left -= f.UncompressedSize64
	}
	for _, f := range zr.File {
		name := strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "./")
		if name == "" || !f.Mode().IsRegular() || strings.HasSuffix(name, "/") {
			continue
		}
		if !fs.ValidPath(name) || !filepath.IsLocal(name) || strings.ContainsRune(name, 0) || (len(name) > 1 && name[1] == ':') {
			return importDamaged()
		}
		if skipImportPath(name) {
			continue
		}
		src, err := f.Open()
		if err != nil {
			return importDamaged()
		}
		err = writeImportFile(filepath.Join(into, filepath.FromSlash(name)), src, int64(f.UncompressedSize64))
		src.Close()
		if err != nil {
			return importDamaged()
		}
	}
	return nil
}

// Match the pack's exclusions in both directions. Finder metadata must not mask a single enclosing folder.
func skipImportPath(rel string) bool {
	return packDropped(rel) || strings.Contains("/"+rel+"/", "/__MACOSX/")
}

func writeImportFile(to string, src io.Reader, size int64) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o777); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	// Read through EOF for the ZIP checksum, but never let a file grow past its budget.
	n, err := io.Copy(out, io.LimitReader(src, size+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && n != size {
		return importDamaged()
	}
	return err
}

// A project zipped together with its folder has the boards (or the entire bundle) one level down.
func importRoot(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(entries) == 1 && entries[0].IsDir() {
		return filepath.Join(dir, entries[0].Name()), nil
	}
	return dir, nil
}

func walkText(dir string, skip map[string]bool, visit func(file string) (bool, error)) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		full := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if !skip[full] {
				found, err := walkText(full, skip, visit)
				if err != nil || found {
					return found, err
				}
			}
		} else if e.Type().IsRegular() && textExt[strings.ToLower(extname(e.Name()))] {
			found, err := visit(full)
			if err != nil || found {
				return found, err
			}
		}
	}
	return false, nil
}

// Scan even large generated bundles in chunks. Keep enough overlap for a path split across reads.
func referencesFolder(file, name string) (bool, error) {
	f, err := os.Open(file)
	if err != nil {
		return false, err
	}
	defer f.Close()
	plain, escaped := []byte(name+"/"), []byte(name+"\\/")
	buf := make([]byte, 32<<10)
	tail := 0
	for {
		n, err := f.Read(buf[tail:])
		chunk := buf[:tail+n]
		if bytes.Contains(chunk, plain) || bytes.Contains(chunk, escaped) {
			return true, nil
		}
		if err == io.EOF {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		tail = min(len(chunk), len(escaped)-1)
		copy(buf, chunk[len(chunk)-tail:])
	}
}

func pruneAttachments(project string) ([]string, error) {
	dropped := []string{}
	skip := map[string]bool{}
	for _, d := range attachmentDirs {
		skip[filepath.Join(project, d)] = true
	}
	for _, name := range attachmentDirs {
		dir := filepath.Join(project, name)
		if !exists(dir) {
			continue
		}
		referenced, err := walkText(project, skip, func(file string) (bool, error) {
			return referencesFolder(file, name)
		})
		if err != nil {
			return nil, err
		}
		if !referenced {
			if err := os.RemoveAll(dir); err != nil {
				return nil, err
			}
			dropped = append(dropped, name)
		}
	}
	return dropped, nil
}

// IsAgentEntry is what an agent could take as its own instructions or settings when it works in the folder: every
// hidden entry, every link and the instruction files read by name.
func IsAgentEntry(e os.DirEntry) bool {
	return strings.HasPrefix(e.Name(), ".") || e.Type()&os.ModeSymlink != 0 || (e.Type().IsRegular() && agentFileName.MatchString(e.Name()))
}

// A Claude Design canvas supplies the board order, labels and dimensions. Match it by the original file
// before unwrapping a frame, and keep boards added after canvas.json was last saved.
func importBoards(project string, canvas []CanvasBoard) ([]Board, error) {
	entries, err := os.ReadDir(project)
	if err != nil {
		return nil, err
	}
	present := map[string]bool{}
	for _, e := range entries {
		if e.Type().IsRegular() && IsBoardFile(e.Name()) && !IsTemplateFile(e.Name()) && ParseBoardPath(e.Name()) != "" {
			present[e.Name()] = true
		}
	}
	if len(present) > LimitBoards {
		return nil, importErr(locale.Pick("The project has too many boards", "В проекте слишком много досок"))
	}
	boards := make([]Board, 0, len(present))
	for _, c := range canvas {
		if present[c.File] {
			title, ok := CleanText(c.Title, LimitTitle)
			if !ok {
				title = BoardTitleOf(c.File)
			}
			boards = append(boards, Board{Path: c.File, Title: title, W: metaSize(c.W), H: metaSize(c.H)})
			delete(present, c.File)
		}
	}
	extra := len(boards)
	for file := range present {
		boards = append(boards, Board{Path: file, Title: BoardTitleOf(file)})
	}
	tail := boards[extra:]
	sort.Slice(tail, func(i, j int) bool {
		a, b := tail[i].Title, tail[j].Title
		if (a == "Все страницы") != (b == "Все страницы") {
			return a == "Все страницы"
		}
		if cmp := compareRuScripts(a, b); cmp != 0 {
			return cmp < 0
		}
		return a < b
	})
	// Without the frame target a wrapper is still an actual board. Listing a missing page would hide it.
	if isRealFile(filepath.Join(project, "lib", "page.html")) {
		for i, board := range boards {
			src, err := os.ReadFile(filepath.Join(project, board.Path))
			if err != nil {
				return nil, err
			}
			if inner := InnerPageBoard(board.Title, jscompat.DecodeUTF8(src)); inner != nil {
				boards[i].Path = inner.Path
			}
		}
	}
	return boards, nil
}

// ImportOptions name an import: Source is a zip or a project folder; SourceName is recorded as where it came from.
type ImportOptions struct {
	Source, ID string
	Title      *string
	SourceName *string
	Force      bool
}

// ImportResult is the project put into the library.
type ImportResult struct {
	ID, Title, Dir string
	Boards         int
	Dropped        []string
}

func boardsJSON(boards []Board) []any {
	out := make([]any, 0, len(boards))
	for _, b := range boards {
		entry := jsvalue.NewObject("title", b.Title, "path", b.Path, "w", sizeValue(b.W), "h", sizeValue(b.H))
		if b.DefaultDevice != "" {
			entry.Set("defaultDevice", b.DefaultDevice)
		}
		if b.ID != "" {
			entry.Set("id", b.ID)
		}
		out = append(out, entry)
	}
	return out
}

func isoNow() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// Do not parse a whole archive's worth of bytes as a board index. Older exports may have no index at all.
func importIndex(name string) (*jsvalue.Object, error) {
	b, err := readFileLimited(name, 16<<20)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, importDamaged()
	}
	data, _ := jsvalue.Parse(b)
	index, _ := data.(*jsvalue.Object)
	return index, nil
}

// prepareImport installs only the project, its metadata and the board index. A whole-project ZIP
// keeps its page ids, notes and deck files. Owner, history and other files at the archive root never travel.
func prepareImport(stage, input string, o ImportOptions) (ImportResult, error) {
	from, err := importRoot(input)
	if err != nil {
		return ImportResult{}, err
	}
	staged := &Library{cfg: Config{LibraryDir: stage}}
	dir, project := staged.ArtifactDir(o.ID), staged.ProjectDir(o.ID)
	if err := os.Mkdir(dir, 0o777); err != nil {
		return ImportResult{}, err
	}
	var savedIndex *jsvalue.Object
	var savedPath string
	var model *ProjectModel
	var dropped []string
	bundle := isRealDir(filepath.Join(from, ProjectDirname)) &&
		(isRealFile(filepath.Join(from, ArtifactFile)) || isRealDir(filepath.Join(from, MetaDirname))) &&
		len(scanBoards(from)) == 0
	if bundle {
		savedPath = filepath.Join(from, ArtifactFile)
		savedIndex, err = importIndex(savedPath)
		if err != nil {
			return ImportResult{}, err
		}
		if meta := filepath.Join(from, MetaDirname); isRealDir(meta) {
			if err := os.Rename(meta, staged.MetaDir(o.ID)); err != nil {
				return ImportResult{}, err
			}
		}
		from = filepath.Join(from, ProjectDirname)
	}
	if err := os.Rename(from, project); err != nil {
		return ImportResult{}, err
	}
	if !bundle {
		dropped, err = pruneAttachments(project)
		if err != nil {
			return ImportResult{}, err
		}
	}

	index, err := importIndex(filepath.Join(project, canvasJSONName))
	if err != nil {
		return ImportResult{}, err
	}
	canvas, canvasTitle := importCanvas(index)
	saved := ParseArtifactFile(savedIndex)
	source := nodeBasename(o.Source)
	if o.SourceName != nil {
		source = *o.SourceName
	}
	var projectMeta *jsvalue.Object
	if bundle && staged.HasMeta(o.ID) {
		var ok bool
		projectMeta, ok = readSmallJSON(filepath.Join(staged.MetaDir(o.ID), MetaProjectFile))
		if !ok {
			return ImportResult{}, importDamaged()
		}
	}
	shown := o.ID
	fallback := zipSuffix.ReplaceAllString(source, "")
	for _, title := range []*string{o.Title, metaText(get(projectMeta, "title"), LimitTitle), saved.Title, canvasTitle, &fallback} {
		if title != nil {
			if clean, ok := CleanText(*title, LimitTitle); ok {
				shown = clean
				break
			}
		}
	}
	if bundle {
		model, err = staged.importBundleModel(o.ID, shown, projectMeta, savedIndex, index)
		if err != nil {
			return ImportResult{}, err
		}
	}
	var boards []Board
	switch {
	case model != nil:
		boards = modelBoards(project, model)
	case len(saved.Boards) > 0:
		boards = MergeBoards(project, saved.Boards)
	default:
		boards, err = importBoards(project, canvas)
		if err != nil {
			return ImportResult{}, err
		}
	}
	if len(boards) == 0 {
		return ImportResult{}, importErr(locale.Pick("The project has no *.dc.html boards: is this really a Claude Design export?", "В проекте нет досок *.dc.html: это точно экспорт Claude Design?"))
	}
	// The bundle carries the original source, import time, stable ids and any extra properties of the
	// index. The ZIP filename describes this transfer only. Retain the index when it is usable.
	out := filepath.Join(dir, ArtifactFile)
	if len(saved.Boards) > 0 && savedIndex.String("title") == shown {
		err = os.Rename(savedPath, out)
	} else {
		meta := savedIndex
		if meta == nil {
			meta = jsvalue.NewObject("v", 1, "title", shown, "source", source, "importedAt", isoNow())
		}
		meta.Set("title", shown)
		if len(saved.Boards) == 0 {
			meta.Set("boards", boardsJSON(boards))
		}
		err = os.WriteFile(out, append(jsvalue.Stringify(meta, "  "), '\n'), 0o666)
	}
	if err != nil {
		return ImportResult{}, err
	}
	return ImportResult{ID: o.ID, Title: shown, Dir: dir, Boards: len(boards), Dropped: dropped}, nil
}

// ImportProject puts an export of the design tool into the library under id.
func (l *Library) ImportProject(o ImportOptions) (ImportResult, error) {
	defer l.listing.invalidateAll()
	if !IsLibraryID(o.ID) {
		return ImportResult{}, importErr(locale.Pick("Design name: lower-case Latin letters, digits and hyphens", "Имя макета: латинские буквы в нижнем регистре, цифры и дефисы"))
	}
	target := l.ArtifactDir(o.ID)
	if exists(target) && !o.Force {
		return ImportResult{}, importConflict(o.ID)
	}
	root := l.Root()
	if err := os.MkdirAll(root, 0o777); err != nil {
		return ImportResult{}, err
	}
	stage := filepath.Join(root, ".importing-"+o.ID+"-"+randomHex(4))
	input := filepath.Join(stage, ".source")
	if err := os.Mkdir(stage, 0o700); err != nil {
		return ImportResult{}, err
	}
	defer os.RemoveAll(stage)
	if err := os.Mkdir(input, 0o777); err != nil {
		return ImportResult{}, err
	}
	st, err := os.Stat(o.Source)
	if err != nil {
		return ImportResult{}, importErr(locale.Pick("The project file was not found", "Файл проекта не найден"))
	}
	if st.IsDir() {
		err = copyTree(o.Source, input)
	} else {
		err = unpack(o.Source, input)
	}
	if err != nil {
		return ImportResult{}, err
	}
	res, err := prepareImport(stage, input, o)
	if err != nil {
		return ImportResult{}, err
	}
	if o.Force && exists(target) {
		trash := filepath.Join(root, ".trash")
		if err := os.MkdirAll(trash, 0o777); err != nil {
			return ImportResult{}, err
		}
		if err := os.Rename(target, filepath.Join(trash, o.ID+"-"+strconv.FormatInt(time.Now().UnixMilli(), 10))); err != nil {
			return ImportResult{}, err
		}
	}
	if !o.Force && exists(target) {
		return ImportResult{}, importConflict(o.ID)
	}
	if err := os.Rename(res.Dir, target); err != nil {
		if errors.Is(err, os.ErrExist) || isNotEmpty(err) {
			return ImportResult{}, importConflict(o.ID)
		}
		return ImportResult{}, err
	}
	l.pushToStore(o.ID)
	res.Dir = target
	return res, nil
}

// A folder import has the same file and byte budgets as an archive. Never copy a link or follow one.
func copyTree(src, dst string) error {
	root, err := os.OpenRoot(src)
	if err != nil {
		return err
	}
	defer root.Close()
	left := int64(LimitUnpackedBytes)
	entries := LimitEntries
	return fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, err error) error {
		if err != nil || rel == "." {
			return err
		}
		entries--
		if entries < 0 {
			return importTooLarge()
		}
		if skipImportPath(rel) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		left -= info.Size()
		if left < 0 {
			return importTooLarge()
		}
		f, err := root.OpenFile(filepath.FromSlash(rel), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
			return importDamaged()
		}
		return writeImportFile(filepath.Join(dst, filepath.FromSlash(rel)), f, info.Size())
	})
}

// TakenArtifactIDs are the ids already in the library.
func (l *Library) TakenArtifactIDs() map[string]bool {
	out := map[string]bool{}
	entries, _ := os.ReadDir(l.Root())
	for _, e := range entries {
		// A stray file or dangling link also occupies the destination of the rename.
		if IsLibraryID(e.Name()) {
			out[e.Name()] = true
		}
	}
	// A deleted project's id stays taken: the gateway's grants and links for it may still be there.
	for id := range l.trashedProjectIDs() {
		out[id] = true
	}
	return out
}

// compareRuScripts is localeCompare(b, 'ru', { numeric: true }) with ICU's Russian script order, which the collator
// here lacks: Cyrillic letters before Latin ones. Latin base letters are moved to a script that sorts after Cyrillic
// (Armenian, in alphabet order with its own cases), so letters of each script keep their order among themselves and
// marks stay secondary differences.
func compareRuScripts(a, b string) int { return compareRu(a, b) }
