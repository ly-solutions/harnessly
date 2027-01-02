package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/apps"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/designkit"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// v2Designly is the machine's design library over v2 (internal/design): a project is made from the library's template
// and a v2 conversation is opened in its folder, instead of the Legacy tab. What the library does not keep itself, the
// kind of a project and which ones the person pinned, is in a file of the data dir.
type v2Designly struct {
	v    *v2Live
	api  *design.API
	file string
	// apps say which projects are documents of the types apps add; the library's list leaves them out. nil where there are none.
	apps *apps.Registry
	// links are the designs each conversation's transcript worked on, whatever its folder.
	links *design.ChatLinks
	// transcripts are those of every agent a conversation has had, the one it has now last; nil: only that one's.
	transcripts func(conv string) []string
	// namer generates a clean short project title from the brief on the chat's own provider; nil falls back to heuristic.
	namer func(c wire.DesignlyCreate, brief string) string
	// disk keeps what the library's list reads of the projects' folders and the transcripts between two lists.
	disk designlyDisk

	mu sync.Mutex
}

var _ wire.DesignlySource = (*v2Designly)(nil)

type designlyState struct {
	Kinds  map[string]wire.DesignKind `json:"kinds"`
	Pinned map[string]bool            `json:"pinned"`
	// CreatedFrom is, by conversation id, the design the conversation was started from: a new project's first chat or
	// a new chat of the design's own column. Only this and the chat's own edits of the design's files make it one of the
	// design's chats: its folder, a design named in a message or opened from the chat do not. The links of
	// the older rule (attachedDesigns, the folder) are not read, and the next write of the file drops them.
	CreatedFrom map[string]string `json:"createdFrom,omitempty"`
	// Mockups are the boards the chats' mockups became, by design.MockupKey: a second press opens the board.
	Mockups map[string]design.MockupBoard `json:"mockups,omitempty"`
	// LastMockup is, by conversation, the project its last mockup went to: the next one goes there too.
	LastMockup map[string]string `json:"lastMockup,omitempty"`
}

// mockupsMax bounds the boards of mockups kept; past it the record starts again (a press then makes a new board).
const mockupsMax = 2000

// createdFromMax bounds the record; the oldest conversations go first (map order is no age, so the cut is by id).
const createdFromMax = 2000

// markCreatedFrom records that conv was started from design.
func markCreatedFrom(st *designlyState, conv, design string) {
	if st.CreatedFrom == nil {
		st.CreatedFrom = map[string]string{}
	}
	st.CreatedFrom[conv] = design
	if len(st.CreatedFrom) > createdFromMax {
		ids := slices.Sorted(maps.Keys(st.CreatedFrom))
		for _, id := range ids[:len(ids)-createdFromMax] {
			delete(st.CreatedFrom, id)
		}
	}
}

func (d *v2Designly) load() designlyState {
	st := designlyState{Kinds: map[string]wire.DesignKind{}, Pinned: map[string]bool{}}
	if raw, err := os.ReadFile(d.file); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.Kinds == nil {
		st.Kinds = map[string]wire.DesignKind{}
	}
	if st.Pinned == nil {
		st.Pinned = map[string]bool{}
	}
	return st
}

// change reads the file, lets f change it and writes it back whole.
func (d *v2Designly) change(f func(*designlyState)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := d.load()
	f(&st)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.file), 0o700); err != nil {
		return err
	}
	tmp := d.file + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, d.file)
}

func (d *v2Designly) state() designlyState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.load()
}

// kindOf is a project's kind. A deck says so in its own folder (meta/deck.json, which every deck has): the library is
// shared, so a deck another runtime made is a deck here too, though this runtime's state file never heard of it
// (a teammate's runtime listed a colleague's deck as a site and opened its slide as a plain page). A video is a
// deck folder with meta/video.json, so it is told first.
func kindOf(st designlyState, lib *design.Library, id string) wire.DesignKind {
	if lib.IsScene3D(id) {
		return wire.DesignScene3D
	}
	return kindFrom(st, id, lib.IsVideo(id), lib.IsDeck(id))
}

// kindOfPart is the kind of a listed project from the part of its folder already read: a 3D scene first.
func kindOfPart(st designlyState, id string, part designlyProject) wire.DesignKind {
	if part.scene3d {
		return wire.DesignScene3D
	}
	return kindFrom(st, id, part.video, part.deck)
}

// kindFrom is kindOf with what the project's folder says already read.
func kindFrom(st designlyState, id string, video, deck bool) wire.DesignKind {
	if video {
		return wire.DesignVideo
	}
	if deck {
		return wire.DesignSlides
	}
	if k, ok := st.Kinds[id]; ok && slicesContainsKind(k) {
		return k
	}
	return wire.DesignSite
}

func slicesContainsKind(k wire.DesignKind) bool {
	for _, x := range wire.DesignKinds {
		if x == k {
			return true
		}
	}
	return false
}

func designlyFail(code wire.RefuseCode, msg, project string) *wire.DesignlyError {
	return &wire.DesignlyError{Code: code, Message: msg, ProjectID: project}
}

// createFailure words a refusal of the library for the page: a validation is a bad request, a taken id a conflict.
func createFailure(err error) error {
	var ce *design.CreateError
	switch {
	case errors.As(err, &ce) && ce.Conflict:
		return designlyFail(wire.RefuseConflict, ce.Msg, "")
	case errors.As(err, &ce):
		return designlyFail(wire.RefuseBadRequest, ce.Msg, "")
	}
	return designlyFail(wire.RefuseInternal, locale.Pick("Could not create the project", "Не удалось создать проект"), "")
}

func (d *v2Designly) Create(ctx context.Context, c wire.DesignlyCreate) (wire.DesignlyCreated, error) {
	lib := d.api.L
	brief, err := design.CleanBrief(c.Brief)
	if err != nil {
		return wire.DesignlyCreated{}, createFailure(err)
	}
	systemLine := ""
	if c.DesignSystem != nil {
		line, ok := d.systemLine(*c.DesignSystem, d.personOf(ctx))
		if !ok {
			return wire.DesignlyCreated{}, designlyFail(wire.RefuseBadRequest, locale.Pick("Unknown design system", "Неизвестная дизайн-система"), "")
		}
		systemLine = line
	}
	if c.Deck != nil {
		// Refused before anything is made: a template's variables that are not plain colours leave no empty project.
		if err := design.ValidateDeckSettings(design.BuildDeckSettings(deckInit(c.Deck))); err != nil {
			return wire.DesignlyCreated{}, createFailure(deckCreateFailure(err))
		}
	}
	if c.Video != nil {
		if err := design.ValidateVideoSettings(design.BuildVideoSettings(videoInit(c.Video))); err != nil {
			return wire.DesignlyCreated{}, createFailure(deckCreateFailure(err))
		}
	}
	title := c.Title
	if design.IsBriefDerivedTitle(title, brief, c.Kind) {
		if d.namer != nil {
			if named := strings.TrimSpace(d.namer(c, brief)); named != "" {
				title = named
			}
		}
		if design.IsBriefDerivedTitle(title, brief, c.Kind) {
			title = design.TitleFromBrief(brief, c.Kind)
		}
	}
	project, err := lib.CreateProject(title)
	if err != nil {
		return wire.DesignlyCreated{}, createFailure(err)
	}
	notStarted := func(why string) error {
		return designlyFail(wire.RefuseInternal, locale.Pick("Project \""+project.Title+"\" was created, but the conversation did not start: ",
			"Проект «"+project.Title+"» создан, но диалог не запустился: ")+why, project.ID)
	}
	// The owner file (personal, v2) is a note for the library's other runtimes and the gateway hears of the project:
	// the project is made without them, nothing stops for it.
	lib.AnnounceNewBy(project.ID, d.api.PersonOf(wire.RequestOf(ctx)))
	if c.DesignSystem != nil {
		d.recordSystem(project.ID, *c.DesignSystem, d.personOf(ctx))
	}
	if err := d.change(func(st *designlyState) { st.Kinds[project.ID] = c.Kind }); err != nil {
		return wire.DesignlyCreated{}, notStarted(err.Error())
	}
	// The settings are the deck's file before the agent starts: the page reads them, the agent is told them.
	// Every deck has the file (the guest side tells a deck by it); a page that sends no settings gets the defaults.
	// A video is a deck folder with its own settings beside the deck's.
	if c.Kind == wire.DesignSlides {
		if err := lib.InitSlides(project.ID, deckInitOf(c)); err != nil {
			return wire.DesignlyCreated{}, notStarted(err.Error())
		}
	}
	if c.Kind == wire.DesignVideo {
		if err := lib.InitDeck(project.ID, deckInitOf(c)); err != nil {
			return wire.DesignlyCreated{}, notStarted(err.Error())
		}
		if err := lib.InitVideo(project.ID, videoInitOf(c)); err != nil {
			return wire.DesignlyCreated{}, notStarted(err.Error())
		}
	}
	art, file, instructions, err := lib.PrepareDialog(project.ID)
	if err != nil {
		return wire.DesignlyCreated{}, notStarted(err.Error())
	}
	// The chat shows the brief as the person typed it; the rest goes in the design's block the page folds.
	task := createTask(lib, project.ID, project.Title, design.WordsAbove(), c, systemLine)
	files, rules := []string{file}, ""
	if c.Provider != wire.ProviderClaude {
		// Only Claude takes instruction files; another agent gets the rules in its first message.
		rules, files = instructions, nil
	}
	prompt := design.DialogMessage(art, brief, task, rules)
	var model *wire.Model
	if c.Model != nil {
		model = &wire.Model{ID: *c.Model, Effort: c.Effort, Ultracode: c.Ultracode, Fast: c.Fast, Permission: c.Permission}
	}
	dir := lib.ArtifactDir(project.ID)
	d.v.starter.promptFiles.Store(dir, files)
	defer d.v.starter.promptFiles.Delete(dir)
	res := d.v.rt.Do(ctx, "designly", wire.ConversationCreateCmd{OpID: "dz-" + randomToken(), Cwd: dir, Provider: c.Provider, Profile: c.Profile, Model: model,
		First: &wire.FirstMessage{ClientID: randomToken(), Text: prompt, AttachmentIDs: append([]string{}, c.AttachmentIDs...)}})
	if res.R != wire.ResultAccepted || res.ID == nil {
		return wire.DesignlyCreated{}, notStarted(string(res.Code))
	}
	// The conversation is the project's: it carries its name, not the start of the first message.
	d.v.rt.Do(ctx, "designly", wire.ConversationRenameCmd{OpID: "dz-" + randomToken(), ID: *res.ID, Title: project.Title})
	d.recordCreated(*res.ID, project.ID)
	return wire.DesignlyCreated{ID: project.ID, Title: project.Title, Conv: *res.ID}, nil
}

// createTask is the task of the first message of a new project: the library's start, the pages, what the project is,
// and for a deck what the person asked of it.
func createTask(lib *design.Library, id, title, brief string, c wire.DesignlyCreate, systemLine string) string {
	if c.Kind == wire.DesignScene3D {
		// A 3D scene is made in a blender-lab project, not in boards: the brief and what to do with the finished .blend.
		return scene3dTask(lib.Config().Texts.CLI, id, title, brief)
	}
	start := lib.NewProjectPrompt(title, brief)
	if c.Kind == wire.DesignSlides {
		start = lib.NewDeckPrompt(title, brief)
	}
	task := start + "\n\n" + lib.PagesHint(id) + "\n\n" + kindLine(c.Kind, lib.Config().Texts.CLI, id)
	if c.Deck != nil {
		task += "\n" + deckLine(c.Deck, lib.Config().Texts.CLI, id)
	}
	if c.Kind == wire.DesignVideo {
		task += "\n" + videoLine(c.Video, lib.Config().Texts.CLI, id)
	}
	if systemLine != "" {
		task += "\n" + systemLine
		if c.Kind == wire.DesignSlides {
			task += " " + locale.Pick("The deck is its brand's: take its colours for `"+lib.Config().Texts.CLI+" design deck "+id+" --colors …`, its font (one that is not Inter, Golos or serif: copy the files "+
				"into project/fonts and set --deck-font in deck-base.css), its logo as it is on the first and the last slide, and its own slide layouts when it has them. "+
				"Components of an app stand only where a slide shows the product's screen (that block carries data-mock).",
				"Презентация — этого бренда: возьми цвета для `"+lib.Config().Texts.CLI+" design deck "+id+" --colors …`, шрифт (если это не Inter, Golos и не serif: скопируй файлы "+
					"в project/fonts и задай --deck-font в deck-base.css), логотип как есть на первый и последний слайд, а если есть макеты слайдов, то и их. "+
					"Компоненты приложения — только там, где слайд показывает экран продукта (на этом блоке data-mock).")
		}
	}
	return task
}

func randomToken() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func kindLine(k wire.DesignKind, cli, id string) string {
	switch k {
	case wire.DesignSlides:
		return locale.Pick("The project is a slide deck: every board is one 16:9 slide. Its colours and font are the --deck-* variables of "+
			"project/deck-theme.css, which the runtime writes: change them with `"+cli+" design deck "+id+"`, not by hand, and write no colour or font "+
			"into a slide, so a change of theme restyles them all. Name the blocks of a slide with data-block=\"<Name>\" (the person points "+
			"at them) and mark what appears on a click with data-step=\"1\", \"2\" and so on. A block the person has moved or retyped by hand "+
			"(a translate: in its style, or a \"Manual edit\" entry in the history) is changed only when asked. A place for a picture is a block "+
			"with data-image-slot and data-image-prompt=\"<what to draw>\": put the picture in yourself with generate_images (the subscription "+
			"models by default), or leave it when the person wants to draw it.",
			"Проект — презентация: каждая доска — один слайд 16:9. Цвета и шрифт — это переменные --deck-* файла project/deck-theme.css, "+
				"его пишет рантайм: меняй их командой `"+cli+" design deck "+id+"`, а не руками, и не вписывай цвета и шрифты в слайд, чтобы смена "+
				"темы перекрашивала все. Блоки слайда называй data-block=\"<Имя>\" (человек указывает на них), а то, что появляется по клику, "+
				"помечай data-step=\"1\", \"2\" и так далее. Блок, который человек подвинул или переписал руками (translate: в его style или "+
				"«Правка вручную» в истории), меняй только по просьбе. Место для картинки — блок с data-image-slot и data-image-prompt=\"<что "+
				"нарисовать>\": вставь картинку сам через generate_images (по умолчанию модели по подписке) или оставь место, если рисовать хочет человек.")
	case wire.DesignVideo:
		return videoKindLine()
	case wire.DesignScene3D:
		return locale.Pick("The project is a 3D scene made in Blender by code.", "Проект — 3D-сцена, собранная в Blender кодом.")
	case wire.DesignDS:
		return locale.Pick("The project is a design system: the boards show its components, tokens and rules.", "Проект — дизайн-система: доски показывают её компоненты, токены и правила.")
	}
	return locale.Pick("The project is a website: the boards are its pages.", "Проект — сайт: доски — его страницы.")
}

// deckInit is the create dialog's deck as the library keeps it.
func deckInit(d *wire.DesignlyDeck) design.DeckInit {
	in := design.DeckInit{Minutes: d.Minutes, Slides: d.Slides, Tone: design.DeckTone(d.Tone), Script: d.Script}
	if d.Style != nil {
		in.Source, in.Layouts, in.Vars = d.Style.Source, d.Style.Layouts, d.Style.Vars
	}
	return in
}

// deckInitOf is the settings a create starts the deck with: the page's, or the defaults.
func deckInitOf(c wire.DesignlyCreate) design.DeckInit {
	if c.Deck != nil {
		return deckInit(c.Deck)
	}
	d := design.DefaultDeckSettings()
	return design.DeckInit{Minutes: d.Minutes, Tone: d.Tone, Script: d.Script}
}

// deckCreateFailure makes a refusal of the deck's settings a bad request for the page, whatever else the library said.
func deckCreateFailure(err error) error {
	var de *design.DeckError
	if errors.As(err, &de) {
		return &design.CreateError{Msg: de.Msg}
	}
	return err
}

// deckLine is the line of the first message that tells the agent what the person asked of the deck, and how its notes
// are kept (meta/notes, written with the CLI).
func deckLine(d *wire.DesignlyDeck, cli, project string) string {
	tone := map[wire.DesignDeckTone][2]string{
		wire.DesignDeckTone("talk"):  {"a live talk: plain spoken sentences", "живое выступление: простые разговорные фразы"},
		wire.DesignDeckTone("biz"):   {"businesslike: precise, no chatter", "по-деловому: точно, без болтовни"},
		wire.DesignDeckTone("short"): {"short: the fewest words that carry the point", "коротко: меньше слов, та же мысль"},
	}[d.Tone]
	// The person may not care about the length or the count: then it is said so, and the choice is the agent's.
	var en, ru []string
	switch {
	case d.Minutes > 0 && d.Slides != nil:
		en = append(en, fmt.Sprintf("%d minutes", d.Minutes), fmt.Sprintf("exactly %d slides", *d.Slides))
		ru = append(ru, fmt.Sprintf("%d минут", d.Minutes), fmt.Sprintf("ровно %d слайдов", *d.Slides))
	case d.Minutes > 0:
		en = append(en, fmt.Sprintf("%d minutes", d.Minutes), "the number of slides is yours to pick for that length")
		ru = append(ru, fmt.Sprintf("%d минут", d.Minutes), "число слайдов подбери сам под эту длину")
	case d.Slides != nil:
		en = append(en, fmt.Sprintf("exactly %d slides", *d.Slides), "the length of the talk is yours to choose")
		ru = append(ru, fmt.Sprintf("ровно %d слайдов", *d.Slides), "длительность выступления выбери сам")
	default:
		en = append(en, "the person did not ask for a length or a slide count: choose both yourself to fit the material")
		ru = append(ru, "длительность и число слайдов человек не задавал: выбери сами под материал")
	}
	out := locale.Pick(fmt.Sprintf("The deck: %s; tone: %s. Keep the tone and what is fixed above; the settings are also in "+
		"meta/deck.json (the runtime owns that file: do not edit it).", strings.Join(en, ", "), tone[0]),
		fmt.Sprintf("Презентация: %s; тон: %s. Держи тон и то, что задано выше; настройки лежат и в "+
			"meta/deck.json (файл ведёт рантайм: не правь его).", strings.Join(ru, ", "), tone[1]))
	if d.Script && d.Minutes > 0 {
		words := d.Minutes * 130
		out += "\n" + locale.Pick(fmt.Sprintf("Write the speaker notes of every slide at about 130 words per minute (about %d words for the whole deck), in the "+
			"tone above, with [pause] and [click] where the speaker pauses or clicks to the next step. Save each slide's notes with "+
			"`%s design notes set %s \"<slide>\" --file -` (the text on stdin); never write meta/notes by hand.", words, cli, project),
			fmt.Sprintf("Напиши заметки докладчика к каждому слайду из расчёта около 130 слов в минуту (около %d слов на всю презентацию) "+
				"в нужном тоне, с [пауза] и [клик] там, где докладчик делает паузу или переходит к следующему шагу. Заметки слайда "+
				"сохраняй командой `%s design notes set %s \"<слайд>\" --file -` (текст на stdin); meta/notes руками не пиши.", words, cli, project))
	} else if d.Script {
		out += "\n" + locale.Pick(fmt.Sprintf("Write the speaker notes of every slide at about 130 words per minute of speech, as long as each slide needs, in the "+
			"tone above, with [pause] and [click] where the speaker pauses or clicks to the next step. Save each slide's notes with "+
			"`%s design notes set %s \"<slide>\" --file -` (the text on stdin); never write meta/notes by hand.", cli, project),
			fmt.Sprintf("Напиши заметки докладчика к каждому слайду из расчёта около 130 слов в минуту речи, такой длины, какая нужна слайду, "+
				"в нужном тоне, с [пауза] и [клик] там, где докладчик делает паузу или переходит к следующему шагу. Заметки слайда "+
				"сохраняй командой `%s design notes set %s \"<слайд>\" --file -` (текст на stdin); meta/notes руками не пиши.", cli, project))
	} else {
		out += "\n" + locale.Pick("No speaker notes: the person speaks without a script. Do not write notes.",
			"Заметок докладчика не нужно: человек говорит без сценария. Заметки не пиши.")
	}
	if d.Style != nil {
		out += "\n" + locale.Pick(fmt.Sprintf("The look comes from the company template %q (%d slide layouts): its colours are already the --deck-* "+
			"variables of project/deck-theme.css; build the slides on them and keep the template's character.", d.Style.Source, d.Style.Layouts),
			fmt.Sprintf("Оформление берётся из шаблона компании %q (макетов слайдов: %d): его цвета уже лежат в переменных --deck-* файла "+
				"project/deck-theme.css; собирай слайды на них и держи характер шаблона.", d.Style.Source, d.Style.Layouts))
	}
	return out
}

// systemLine is the line of the first message that names the design system to build on.
func (d *v2Designly) systemLine(sys, person string) (string, bool) {
	for _, s := range d.systems(person) {
		if s.info.ID != sys {
			continue
		}
		switch {
		case s.dir != "":
			return locale.Pick("Build it on the design system \""+s.info.Label+"\": its folder is "+s.dir+"; read its README first.",
				"Строй на дизайн-системе «"+s.info.Label+"»: её папка "+s.dir+", сначала прочитай её README."), true
		case strings.HasPrefix(s.info.ID, "kit:"):
			return locale.Pick("Build it on the UI kit \""+s.info.Label+"\" installed on this machine ("+s.info.Desc+"): its files are in "+s.kit+", read its README first.",
				"Строй на UI-ките «"+s.info.Label+"», он установлен на машине ("+s.info.Desc+"): его файлы в "+s.kit+", сначала прочитай README."), true
		}
		return locale.Pick("Build it on the design system of the project \""+s.info.Label+"\" of the library.",
			"Строй на дизайн-системе проекта «"+s.info.Label+"» из библиотеки."), true
	}
	return "", false
}

// recordSystem notes on the project the design system or kit it is built on, for the library's filter; a failed write
// only costs the project its place in that filter.
func (d *v2Designly) recordSystem(project, sys, person string) {
	for _, s := range d.systems(person) {
		if s.info.ID != sys {
			continue
		}
		if err := d.api.L.SetSystem(project, design.System{ID: s.info.ID, Label: s.info.Label}); err != nil {
			if log := d.api.L.Config().Log; log != nil {
				log("warn", "design: the design system of a project was not recorded", err)
			}
		}
		return
	}
}

// recordCreated keeps that conv was started from design; a failed write only costs the chat its place in the list.
func (d *v2Designly) recordCreated(conv, design string) {
	if err := d.change(func(st *designlyState) { markCreatedFrom(st, conv, design) }); err != nil {
		if log := d.api.L.Config().Log; log != nil {
			log("warn", "design: the chat started from a design was not recorded", err)
		}
	}
}

// personOf is the address of the person whose page made the call, or "" (the runtime's own person).
func (d *v2Designly) personOf(ctx context.Context) string {
	if p := design.PersonIn(ctx); p != "" {
		return p
	}
	return d.api.PersonOf(wire.RequestOf(ctx))
}

// Chat records that the person started conversation conv from the design's own column (POST /api/v2/designly/chat).
func (d *v2Designly) Chat(ctx context.Context, id, conv string) error {
	if d.api.L.ReadArtifact(id) == nil || !d.api.L.CanFor(id, design.RoleView, d.personOf(ctx)) {
		return designlyFail(wire.RefuseNotFound, locale.Pick("The design is gone", "Макета больше нет"), "")
	}
	convs, err := d.v.rt.Conversations(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(convs.Conversations, func(c wire.Conversation) bool { return c.ID == conv }) {
		return designlyFail(wire.RefuseNotFound, locale.Pick("The conversation is gone", "Чата больше нет"), "")
	}
	d.recordCreated(conv, id)
	return nil
}

func (d *v2Designly) Pin(ctx context.Context, id string, pinned bool) error {
	// A project the person has no role in answers as a missing one.
	if d.api.L.ReadArtifact(id) == nil || !d.api.L.CanFor(id, design.RoleView, d.personOf(ctx)) {
		return designlyFail(wire.RefuseNotFound, locale.Pick("The design is gone", "Макета больше нет"), "")
	}
	return d.change(func(st *designlyState) {
		if pinned {
			st.Pinned[id] = true
		} else {
			delete(st.Pinned, id)
		}
	})
}

// Line is a design attached to a message of conversation conv (convo.Refs): where the project is and the rules a
// design dialog works by. Naming a design is no work on it: the chat joins the design's chats only once it edits its
// files.
func (d *v2Designly) Line(conv string, r wire.MessageRef) (string, wire.RefuseCode) {
	lib := d.api.L
	art, rules, _, err := lib.PrepareDialog(r.ID)
	switch {
	case errors.Is(err, design.ErrGone):
		return "", wire.RefuseNotFound
	case err != nil:
		return "", wire.RefuseInternal
	}
	// The chip a mockup's press put on the field names its board: the agent hears the mockup is that board now.
	return lib.AttachedLine(art, rules) + lib.MockupNote(art, r.Target), ""
}

// v2Refs gives the conversations the library's designs once it is there (it is made after the runtime).
type v2Refs struct{ v *v2Live }

func (r v2Refs) Line(conv string, ref wire.MessageRef) (string, wire.RefuseCode) {
	if r.v.designly == nil {
		return "", wire.RefuseUnsupported
	}
	return r.v.designly.Line(conv, ref)
}

func (d *v2Designly) Library(ctx context.Context) (wire.DesignLibrary, error) {
	lib := d.api.L
	port, err := lib.EnsureServer()
	if err != nil {
		return wire.DesignLibrary{}, designlyFail(wire.RefuseInternal, locale.Pick("Could not open the design library", "Не удалось открыть библиотеку макетов"), "")
	}
	convs, err := d.v.rt.Conversations(ctx)
	if err != nil {
		return wire.DesignLibrary{}, err
	}
	if !d.disk.demoSeeded(lib) {
		if _, err := d.seedDemo(lib, false); err != nil {
			if log := lib.Config().Log; log != nil {
				log("warn", "design: the demo projects were not copied", err)
			}
		}
	}
	st := d.state()
	person := d.personOf(ctx)
	arts := lib.VisibleToFor(lib.ListArtifacts(), person)
	out := wire.DesignLibrary{Port: port, Root: lib.Root(), Artifacts: make([]wire.DesignArtifact, 0, len(arts))}
	touched := d.touched(convs.Conversations)
	// Without an identity nobody is "me": the owners still show.
	me, _ := lib.IdentityOf(person)
	// Whose each chat is: the person it was started for; a chat from before that was recorded is the runtime's.
	chatPerson := make(map[string]string, len(convs.Conversations))
	for _, c := range convs.Conversations {
		chatPerson[c.ID] = c.Person
	}
	names := map[string]string{}
	nameOf := func(address string) string {
		if n, ok := names[address]; ok {
			return n
		}
		who, err := lib.IdentityOf(address)
		n := ""
		if err == nil {
			n = who.Person
		}
		names[address] = n
		return n
	}
	now := time.Now()
	releases := lib.Releases()
	// A document of a type an app adds is opened in the app's editor, not listed as a site, a deck or a video; one of a
	// type made of Sinopia's own site is a site with the app's label.
	var appDocs map[string]string
	extends := map[string]wire.DesignAppKind{}
	if d.apps != nil {
		appDocs = d.apps.DocKinds()
		if kinds, err := d.apps.Kinds(); err == nil {
			for _, k := range kinds {
				if k.Extends != "" {
					extends[k.ID] = wire.DesignAppKind{ID: k.ID, Title: k.Title, App: k.App, AppName: k.AppName}
				}
			}
		}
	}
	for _, a := range arts {
		var appKind *wire.DesignAppKind
		if kind, ok := appDocs[a.ID]; ok {
			ext, made := extends[kind]
			if !made {
				continue
			}
			appKind = &ext
		}
		part := d.disk.project(lib, a.ID, readDesignlyProject)
		item := wire.DesignArtifact{ID: a.ID, Title: a.Title, UpdatedAt: wire.Ms(a.UpdatedAt), Kind: kindOfPart(st, a.ID, part), Pinned: st.Pinned[a.ID],
			ProjectPath: a.ProjectPath, Boards: []wire.DesignBoard{}, Convs: []string{}, Role: wire.DesignRole(lib.RoleOf(a.ID, me, now)),
			AppKind: appKind}
		if a.Cover != nil && *a.Cover != "" {
			item.Cover = a.Cover
		}
		item.Check = wireCheck(recordCheck(lib.CheckSummaryOf(a.ID)))
		if releases != nil {
			item.Release = wireRelease(recordRelease(lib.ProjectReleaseOf(a.ID, releases)))
		}
		if owner, ok := part.owner, part.owned; ok {
			item.Owner = &wire.DesignOwner{Name: owner.Name, Me: owner.Mine(me)}
			lib.ClaimOnce(a.ID, owner, me)
		}
		for _, b := range a.Boards {
			title := b.Title
			if title == "" {
				title = b.Path
			}
			if b.Path != "" && len(item.Boards) < wire.DesignBoardsMax {
				item.Boards = append(item.Boards, wire.DesignBoard{Title: title, DefaultDevice: b.DefaultDevice, Path: b.Path})
			}
		}
		// The chats started from the design, then the ones that edited its files.
		for _, c := range convs.Conversations {
			if st.CreatedFrom[c.ID] == a.ID {
				item.Convs = append(item.Convs, c.ID)
			}
		}
		for _, id := range touched[a.ID] {
			if !slices.Contains(item.Convs, id) {
				item.TouchedBy = append(item.TouchedBy, id)
			}
		}
		ownerName := ""
		if item.Owner != nil {
			ownerName = item.Owner.Name
		}
		item.People = designPeople(ownerName, append(append([]string(nil), item.Convs...), item.TouchedBy...), chatPerson, nameOf)
		out.Artifacts = append(out.Artifacts, item)
	}
	return out, nil
}

// designPeople names who worked on a design: its owner, then the person of each of its chats, each once and by name —
// never an address or a chat id. A chat the list does not have is left out.
func designPeople(owner string, chats []string, personOf map[string]string, nameOf func(address string) string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(name string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[strings.ToLower(name)] || wire.ValidConvID(name) || strings.Contains(name, "@") || len(out) >= wire.DesignPeopleMax {
			return
		}
		seen[strings.ToLower(name)] = true
		out = append(out, name)
	}
	add(owner)
	for _, id := range chats {
		if address, ok := personOf[id]; ok {
			add(nameOf(address))
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// touched are, by design, the conversations whose transcripts worked on it, the latest activity first.
func (d *v2Designly) touched(convs []wire.Conversation) map[string][]string {
	if d.links == nil {
		return nil
	}
	transcripts := map[string][]string{}
	last := map[string]int64{}
	for _, c := range convs {
		if paths := transcriptsOf(d.transcripts, c); len(paths) > 0 {
			transcripts[c.ID] = paths
			last[c.ID] = int64(c.LastActivityAt)
		}
	}
	return design.ChatsOf(d.disk.linked(convs, transcripts, time.Now(), d.links.Designs), transcripts, last)
}

// backfill reads behind the transcripts of every conversation, for the links of the chats from before; until ctx ends.
func (d *v2Designly) backfill(ctx context.Context) {
	if d.links == nil {
		return
	}
	d.links.Backfill(d.v.rt.Transcripts())
	d.links.Run(ctx)
}

// designSystem is a design system of the machine and where its files are.
type designSystem struct {
	info wire.DesignSystemInfo
	// kit is the folder of an installed kit's newest version.
	kit string
	dir string
}

var uuidSuffix = regexp.MustCompile(`-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// readmeInfo is the heading and the first line of prose of a README, "" when there is none.
func readmeInfo(dir string) (label, desc string) {
	raw, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil {
		return "", ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "<!--"):
		case strings.HasPrefix(line, "#"):
			if label == "" {
				label = strings.TrimSpace(strings.TrimLeft(line, "#"))
			}
		default:
			if desc == "" {
				desc = line
			}
		}
		if label != "" && desc != "" {
			break
		}
	}
	if rs := []rune(desc); len(rs) > 160 {
		desc = string(rs[:159]) + "…"
	}
	return label, desc
}

func prettify(base string) string {
	s := strings.ReplaceAll(base, "-", " ")
	if s == "" {
		return base
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// systems are the design systems the machine has: those the library's template carries in its project/_ds, the projects
// of the library made as design systems, and the UI kits installed on the machine.
func (d *v2Designly) systems(person string) []designSystem {
	lib := d.api.L
	var out []designSystem
	seen := map[string]bool{}
	add := func(s designSystem) {
		if !seen[s.info.ID] {
			seen[s.info.ID] = true
			out = append(out, s)
		}
	}
	scan := func(projectRoot string) {
		dsDir := filepath.Join(projectRoot, design.ProjectDirname, "_ds")
		entries, err := os.ReadDir(dsDir)
		if err != nil {
			return
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			base := uuidSuffix.ReplaceAllString(e.Name(), "")
			dir := filepath.Join(dsDir, e.Name())
			label, desc := readmeInfo(dir)
			if label == "" {
				label = prettify(base)
			}
			add(designSystem{info: wire.DesignSystemInfo{ID: base, Label: label, Desc: desc}, dir: dir})
		}
	}
	scan(lib.TemplateDir())
	st := d.state()
	var ds []string
	for id, k := range st.Kinds {
		if k == wire.DesignDS {
			ds = append(ds, id)
		}
	}
	sort.Strings(ds)
	for _, id := range ds {
		a := lib.ReadArtifact(id)
		if a == nil || !lib.CanFor(id, design.RoleView, person) {
			continue
		}
		scan(lib.ArtifactDir(id))
		add(designSystem{info: wire.DesignSystemInfo{ID: id, Label: a.Title, Desc: locale.Pick("A design system project of the library", "Проект-дизайн-система из библиотеки")}})
	}
	for _, k := range designkit.List(lib.KitsDir()) {
		if len(k.Versions) == 0 {
			continue
		}
		add(designSystem{info: wire.DesignSystemInfo{ID: "kit:" + k.ID, Label: k.ID, Desc: locale.Pick("UI kit, version ", "UI-кит, версия ") + k.Versions[0].Version}, kit: filepath.Join(lib.KitsDir(), k.ID, k.Versions[0].Version)})
	}
	return out
}

func (d *v2Designly) Systems(ctx context.Context) ([]wire.DesignSystemInfo, error) {
	out := []wire.DesignSystemInfo{}
	for _, s := range d.systems(d.personOf(ctx)) {
		out = append(out, s.info)
	}
	return out, nil
}

// mockupStore keeps which board each mockup became in the designly state file.
type mockupStore struct{ d *v2Designly }

func (m mockupStore) Mockup(key string) (design.MockupBoard, bool) {
	b, ok := m.d.state().Mockups[key]
	return b, ok
}

func (m mockupStore) SetMockup(key string, b design.MockupBoard) error {
	return m.d.change(func(st *designlyState) {
		if st.Mockups == nil || len(st.Mockups) >= mockupsMax {
			st.Mockups = map[string]design.MockupBoard{}
		}
		st.Mockups[key] = b
	})
}

// FromHTML makes a board of a mockup of conversation c.Conv's feed (POST /api/v2/designly/from-html): in
// the design open beside the chat, the one the chat was started from or the one its last mockup went to, when the
// person may edit it, else in a new project of theirs; the same mockup is the same board ever after. The chat's pane is
// asked to show the board; the page puts the design on the chat's field, so the agent reads where the mockup now is.
func (d *v2Designly) FromHTML(ctx context.Context, c wire.DesignlyFromHTML) (wire.DesignlyMockup, error) {
	if d.v.rt == nil {
		return wire.DesignlyMockup{}, designlyFail(wire.RefuseUnsupported, "no conversations", "")
	}
	if _, ok := d.v.rt.Record(c.Conv); !ok {
		return wire.DesignlyMockup{}, designlyFail(wire.RefuseNotFound, locale.Pick("No such chat", "Нет такого чата"), "")
	}
	st := d.state()
	lib := d.api.L
	person := d.personOf(ctx)
	// A deck, a video or a design system takes no board of a page's mockup.
	fits := func(id string) bool {
		k := kindOf(st, lib, id)
		return k != wire.DesignSlides && k != wire.DesignVideo && k != wire.DesignDS && k != wire.DesignScene3D
	}
	spec := design.MockupSpec{Conv: c.Conv, HTML: c.HTML, Title: c.Title, Person: person, Fits: fits,
		Candidates: []string{c.Project, st.CreatedFrom[c.Conv], st.LastMockup[c.Conv]}}
	b, err := lib.BoardOfMockup(spec, mockupStore{d})
	if err != nil {
		if errors.Is(err, design.ErrMockupEmpty) {
			return wire.DesignlyMockup{}, designlyFail(wire.RefuseBadRequest, locale.Pick("The mockup is empty", "Макет пустой"), "")
		}
		var pe *design.PageError
		if errors.As(err, &pe) {
			return wire.DesignlyMockup{}, designlyFail(wire.RefuseBadRequest, pe.Msg, b.Project)
		}
		return wire.DesignlyMockup{}, createFailure(err)
	}
	if !b.Existing {
		_ = d.change(func(st *designlyState) {
			if st.LastMockup == nil || len(st.LastMockup) >= mockupsMax {
				st.LastMockup = map[string]string{}
			}
			st.LastMockup[c.Conv] = b.Project
			// A project made for the chat's mockup is the chat's design: its chats list it, and the next mockup goes there.
			if b.NewProject {
				st.Kinds[b.Project] = wire.DesignSite
				markCreatedFrom(st, c.Conv, b.Project)
			}
		})
	}
	return wire.DesignlyMockup{Project: b.Project, ProjectTitle: b.ProjectTitle, Page: b.Page, File: b.File, Title: b.Title,
		NewProject: b.NewProject, Existing: b.Existing, Opened: d.v.showDesign(c.Conv, b.Project, b.File) == nil}, nil
}
