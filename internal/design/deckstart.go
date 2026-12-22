package design

import (
	"bytes"
	"embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// What a new slide deck starts with: a board template of a slide, the sheet with the deck's margins and type sizes
// (deck-base.css, the project's own once it is there), the fonts as files of the project, so a slide looks the same on
// a machine with none installed, in an export and for a guest, and a set of layouts a page is made from.

//go:embed newdeck
var newDeckFS embed.FS

const (
	// DeckBaseCSS is the deck's margins, type sizes and grounds. The agent and the person may change it.
	DeckBaseCSS  = "project/deck-base.css"
	deckFontsDir = "fonts"
	// deckLayoutKit is the first part of a built-in layout's address: deck/<id>.
	deckLayoutKit = "deck"
)

func newDeckFile(name string) []byte {
	b, err := newDeckFS.ReadFile("newdeck/" + name)
	if err != nil {
		panic("design: a file of the deck starter is missing from the build: " + name)
	}
	return b
}

const (
	cyrillicRange = "U+0301,U+0400-045F,U+0490-0491,U+04B0-04B1,U+2116"
	latinRange    = "U+0000-00FF,U+0131,U+0152-0153,U+02BB-02BC,U+02C6,U+02DA,U+02DC,U+2000-206F,U+20AC,U+2122,U+2191,U+2193,U+2212,U+2215,U+FEFF,U+FFFD"
	rubleRange    = "U+20BD"
)

// deckFontFamilies are the built-in fonts that come as files: the family and the files' stem.
var deckFontFamilies = map[string]struct{ family, stem string }{
	"inter": {"Inter", "inter"},
	"golos": {"Golos Text", "golos-text"},
	"serif": {"Source Serif 4", "source-serif-4"},
}

// deckFontFile is a font file of the starter; Inter's letters are those of the videos' kit.
func deckFontFile(name string) ([]byte, error) {
	if b, err := newDeckFS.ReadFile("newdeck/fonts/" + name); err == nil {
		return b, nil
	}
	return motionKitFS.ReadFile("vendor/motion/fonts/" + name)
}

// deckFontFaces are the @font-face rules of a built-in font and the files they name; "" for a font with none.
func deckFontFaces(id string) (string, []string) {
	f, ok := deckFontFamilies[id]
	if !ok {
		return "", nil
	}
	var css strings.Builder
	var files []string
	for _, part := range [][2]string{{"cyrillic", cyrillicRange}, {"latin", latinRange}, {"ruble", rubleRange}} {
		name := f.stem + "-" + part[0] + "-wght-normal.woff2"
		files = append(files, name)
		css.WriteString("@font-face{font-family:\"" + f.family + "\";src:url(\"./" + deckFontsDir + "/" + name + "\") format(\"woff2\");font-weight:200 900;" +
			"font-display:block;unicode-range:" + part[1] + "}\n")
	}
	return css.String(), files
}

// writeDeckFonts puts a built-in font's files into the project and answers its @font-face rules.
func (l *Library) writeDeckFonts(id, font string) (string, error) {
	css, files := deckFontFaces(font)
	if css == "" {
		return "", nil
	}
	dir := filepath.Join(l.ProjectDir(id), deckFontsDir)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return "", err
	}
	if !isRealDir(dir) {
		return "", errors.New("project/" + deckFontsDir + " is not a folder")
	}
	for _, name := range files {
		raw, err := deckFontFile(name)
		if err != nil {
			return "", err
		}
		if _, err := writeIfChanged(filepath.Join(dir, name), raw); err != nil {
			return "", err
		}
	}
	return css, nil
}

// InitSlides makes a new project a slide deck: its settings, and the files its slides start from.
func (l *Library) InitSlides(id string, in DeckInit) error {
	s := BuildDeckSettings(in)
	if err := l.WriteDeckSettings(id, s); err != nil {
		return err
	}
	if file := l.deckFile(id, DeckBaseCSS); !exists(file) {
		if _, err := writeIfChanged(file, newDeckFile("deck-base.css")); err != nil {
			return err
		}
	}
	// A library's own board template stays; only the one shipped with the runtime gives way to a slide's.
	tpl := filepath.Join(l.ProjectDir(id), "_board-template.html")
	if b, err := readFileLimited(tpl, 2<<20); err == nil && bytes.Equal(bytes.TrimSpace(b), bytes.TrimSpace(defaultBoardTemplate())) {
		if _, err := writeIfChanged(tpl, newDeckFile("board.html")); err != nil {
			return err
		}
	}
	// Now that it is a deck, its stylesheet gets the font's files (WriteDeckSettings).
	return l.WriteDeckSettings(id, s)
}

// DeckLayout is a built-in slide layout.
type DeckLayout struct {
	ID string `json:"id"`
	// Says ends the sentence "this slide …": layouts of one group stand together in the list.
	Says string `json:"says"`
	Name string `json:"name"`
	// Use is what a slide says when this layout is the one for it.
	Use string `json:"use"`
}

// Address is what `design page create --layout` takes.
func (d DeckLayout) Address() string { return deckLayoutKit + "/" + d.ID }

// DeckLayouts are the built-in layouts by what a slide says. The groups are questions a title answers, not a deck's
// order: read as an order, the list gives every deck one skeleton.
func DeckLayouts() []DeckLayout {
	p := locale.Pick
	thing, amount, change, choice := p("shows the thing itself", "показывает сам предмет"), p("says how much", "говорит, сколько"),
		p("says what comes after what", "говорит, что за чем"), p("sets one against another", "сравнивает")
	claim, people := p("says one thing", "говорит одно"), p("is about people", "говорит о людях")
	opens, ends := p("opens the talk", "открывает рассказ"), p("ends it", "завершает рассказ")
	return []DeckLayout{
		{"split", thing, p("Half and half", "Пополам"), p("a picture and the claim it proves, side by side", "картинка и рядом мысль, которую она доказывает")},
		{"image", thing, p("Full picture", "Во весь слайд"), p("a place or a scene to be in, one line on it", "место или сцена, в которую попадаешь, и одна строка")},
		{"screen", thing, p("Screen", "Экран"), p("a screenshot of a product: the part you talk about, larger than life", "скриншот продукта: та часть, о которой речь, крупнее, чем в жизни")},
		{"anatomy", thing, p("Named parts", "Из чего состоит"), p("two to four parts of one thing, named around it", "две-четыре части одного предмета, подписанные вокруг него")},
		{"number", amount, p("One number", "Одно число"), p("a single figure that surprises", "одна цифра, которая удивляет")},
		{"numbers", amount, p("Three numbers", "Три числа"), p("two or three figures, one of them leads", "две-три цифры, одна из них главная")},
		{"chart", amount, p("Columns", "Столбцы"), p("one quantity over time, four to twelve periods", "одна величина во времени, от четырёх до двенадцати периодов")},
		{"bars", amount, p("Bars", "Полосы"), p("one quantity over several names, the largest first", "одна величина у нескольких названий, от большего к меньшему")},
		{"share", amount, p("Parts of a whole", "Доли целого"), p("where a budget, a day or a price goes: two to four shares", "на что уходит бюджет, день или цена: две-четыре доли")},
		{"steps", change, p("Path", "Путь"), p("three actions, each impossible without the one before, and the result; not for features or advantages", "три действия, где следующее невозможно без прошлого, и итог; не для свойств и преимуществ")},
		{"timeline", change, p("Dates", "Даты"), p("a plan or a history with real dates", "план или история с настоящими датами")},
		{"compare", choice, p("Two states", "Два состояния"), p("before and after or two choices, one figure or phrase for each", "до и после или два выбора, у каждого одна цифра или фраза")},
		{"table", choice, p("Table", "Таблица"), p("three to six rows of facts over two to five columns", "три-шесть строк фактов на два-пять столбцов")},
		{"statement", claim, p("Statement", "Мысль"), p("a turn of the story in one sentence", "поворот рассказа одной фразой")},
		{"list", claim, p("List", "Список"), p("three or four equal points that are not steps, numbers or things to show; once a deck at most", "три-четыре равных пункта, которые не шаги, не цифры и не предметы; не больше раза за презентацию")},
		{"quote", people, p("Quote", "Цитата"), p("what a real person said, with the name", "что сказал живой человек, с именем")},
		{"team", people, p("Team", "Команда"), p("three to five names and what each answers for", "три-пять имён и за что каждый отвечает")},
		{"cover", opens, p("Cover with an object", "Обложка с предметом"), p("the subject is a thing that can be drawn or cut out", "тема — предмет, который можно нарисовать или вырезать")},
		{"cover-picture", opens, p("Cover with a scene", "Обложка со сценой"), p("the subject is a place, people at work, a wide picture", "тема — место, люди за делом, широкая картинка")},
		{"cover-type", opens, p("Cover of type", "Обложка из букв"), p("the subject is an idea, a result or a report: words are the picture", "тема — идея, итог или отчёт: слова и есть картинка")},
		{"closing", ends, p("Ask", "Просьба"), p("one thing to do and a contact", "одно действие и контакт")},
		{"closing-picture", ends, p("Ask with a picture", "Просьба с картинкой"), p("the cover's thing comes back changed, and the ask", "предмет с обложки возвращается изменившимся, и просьба")},
	}
}

var (
	// A layout's words are in both languages, ‹en¦ru›. In an attribute they are names and lose the marks; on the slide the
	// marks stay: they are how the check knows a sample was left.
	deckLayoutAttrRe = regexp.MustCompile(`="‹([^¦›]*)¦([^›]*)›"`)
	deckLayoutTextRe = regexp.MustCompile(`‹([^¦›]*)¦([^›]*)›`)
	deckBoardMain    = regexp.MustCompile(`(?s)(<main class="board">).*?(</main>)`)
)

// builtinLayout is the board of a built-in layout; false when the address is not one's.
func builtinLayout(address string) ([]byte, bool, error) {
	id, ok := strings.CutPrefix(address, deckLayoutKit+"/")
	if !ok || strings.Contains(id, "/") {
		return nil, false, nil
	}
	for _, d := range DeckLayouts() {
		if d.ID != id {
			continue
		}
		pick := locale.Pick("$1", "$2")
		body := deckLayoutAttrRe.ReplaceAllString(string(newDeckFile("layouts/"+id+".html")), `="`+pick+`"`)
		body = deckLayoutTextRe.ReplaceAllString(body, "‹"+pick+"›")
		return deckBoardMain.ReplaceAll(newDeckFile("board.html"), []byte("${1}\n"+strings.ReplaceAll(body, "$", "$$")+"${2}")), true, nil
	}
	return nil, true, pageErr(404, locale.Pick("No such slide layout: "+address+" (see `design layouts`)", "Нет такого макета слайда: "+address+" (смотрите `design layouts`)"))
}

// CreateSlide is CreatePage of a deck: a slide from a layout takes the place of the one empty slide a new deck comes with,
// so the cover too is chosen by what the deck is about.
func (l *Library) CreateSlide(id string, s PageSpec) (Page, error) {
	blank := ""
	if s.Layout != "" && l.IsSlides(id) {
		if m, err := l.requireModel(id); err == nil && len(m.Pages) == 1 {
			if empty, _, _ := l.boardMeta(id, m.Pages[0].File); empty {
				blank = m.Pages[0].ID
			}
		}
	}
	made, err := l.CreatePage(id, s)
	if err == nil && blank != "" {
		_, err = l.RemovePage(id, blank)
	}
	return made, err
}

// DeckLook is a change of a deck's look asked for from the command line: a theme or a palette of its own, and the font.
type DeckLook struct {
	Theme, Font     string
	Bg, Ink, Accent string
	Force           bool
}

const ownThemeID = "own"

// SetDeckLook changes the look of a deck. A look the person picked, or a company template's, is theirs: it is changed
// only when they asked for it (Force).
func (l *Library) SetDeckLook(id string, look DeckLook) (DeckSettings, error) {
	if !l.IsDeck(id) {
		return DeckSettings{}, deckErr(http404, "No such presentation", "Нет такой презентации")
	}
	s, err := l.ReadDeckSettings(id)
	if err != nil {
		return DeckSettings{}, err
	}
	if look.Theme == "" && look.Font == "" && look.Bg == "" && look.Ink == "" && look.Accent == "" {
		return s, nil
	}
	if s.Picked && !look.Force {
		return DeckSettings{}, deckErr(http409, "The person picked this deck's theme or font: keep it, or repeat with --force when they ask for another",
			"Тему или шрифт этой презентации выбрал человек: оставь их, а если просят другие, повтори с --force")
	}
	if look.Bg != "" || look.Ink != "" || look.Accent != "" {
		vars, err := DeckPalette(look.Bg, look.Ink, look.Accent)
		if err != nil {
			return DeckSettings{}, err
		}
		own := DeckTheme{ID: ownThemeID, Name: locale.Pick("This deck", "Своя"), Vars: vars}
		themes := []DeckTheme{own}
		for _, t := range DeckThemesOf(s) {
			if t.ID != ownThemeID && len(themes) < maxDeckThemes {
				themes = append(themes, t)
			}
		}
		s.Themes, s.Theme = themes, ownThemeID
	}
	if look.Theme != "" {
		s.Theme = look.Theme
	}
	if look.Font != "" {
		s.Font = look.Font
	}
	// Picked stays as it was: an agent's choice is not the person's.
	return s, l.WriteDeckSettings(id, s)
}

// deckStarterFiles lists the starter, for a test that nothing is missing from the build.
func deckStarterFiles() []string {
	var out []string
	_ = fs.WalkDir(newDeckFS, "newdeck", func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			out = append(out, strings.TrimPrefix(p, "newdeck/"))
		}
		return err
	})
	return out
}

// DeckLookAnswer is the answer of the look command.
type DeckLookAnswer struct {
	OK     bool     `json:"ok"`
	Theme  string   `json:"theme"`
	Font   string   `json:"font"`
	Themes []string `json:"themes"`
	// Picked: the person chose the look, a change needs force.
	Picked bool              `json:"picked"`
	Vars   map[string]string `json:"vars"`
}

func deckLookOf(s DeckSettings) DeckLookAnswer {
	out := DeckLookAnswer{OK: true, Theme: s.Theme, Font: s.Font, Themes: []string{}, Picked: s.Picked}
	for _, t := range DeckThemesOf(s) {
		out.Themes = append(out.Themes, t.ID)
		if t.ID == s.Theme {
			out.Vars = t.Vars
		}
	}
	return out
}
