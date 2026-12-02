package design

import (
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// PageDeviceIDs are the opening device presets offered by the site viewer and the agent CLI.
const PageDeviceIDs = "fill overview ipse ip14 ip15 ipair ip16 s24 s24u flip fold px9 duo bare ipad ipad9 tabs9 lap fhd"

var pageDeviceIDs = strings.Fields(PageDeviceIDs)

func validPageDevice(device string) bool {
	return device == "" || slices.Contains(pageDeviceIDs, device)
}

// SetPageDevice sets the initial viewport shared by everyone opening the page.
func (l *Library) SetPageDevice(id, ref, device string) (Page, error) {
	if !validPageDevice(device) {
		return Page{}, pageErr(400, locale.Pick("Unknown display device", "Неизвестное устройство просмотра"))
	}
	mu := l.lockOf("boards\x00" + id)
	mu.Lock()
	defer mu.Unlock()
	if !IsLibraryID(id) || !isRealDir(l.ProjectDir(id)) {
		return Page{}, pageErr(404, locale.Pick("No such project", "Нет такого проекта"))
	}
	m := l.ReadModel(id)
	if m == nil {
		return l.setLegacyPageDevice(id, ref, device)
	}
	p, err := ResolvePage(m, ref)
	if err != nil {
		if pe, ok := err.(*PageError); !ok || pe.Status != 404 {
			return Page{}, err
		}
		// Agents can add a board file directly to a modeled project. Register just the page being configured.
		pending := &ProjectModel{}
		for _, b := range modelBoards(l.ProjectDir(id), m) {
			if b.ID == "" {
				pending.Pages = append(pending.Pages, Page{File: b.Path, Title: b.Title, W: b.W, H: b.H})
			}
		}
		p, err = ResolvePage(pending, ref)
		if err != nil {
			return Page{}, err
		}
		if device == "" {
			return p, nil
		}
		if len(m.Pages) >= LimitBoards {
			return Page{}, pageErr(422, locale.Pick("The project has too many pages", "В проекте слишком много страниц"))
		}
		order := maxOrder(m) + 1
		p.ID, p.Order = NewPageID(), &order
	}
	p.DefaultDevice = device
	changed, err := l.writePage(id, p)
	if err != nil {
		return Page{}, err
	}
	if changed {
		l.afterPageChange(id)
	}
	return p, nil
}

// Older projects store their board list in artifact.json. Keep that format and any extra fields until the project is migrated.
func (l *Library) setLegacyPageDevice(id, ref, device string) (Page, error) {
	m := l.MigrationModel(id)
	if m == nil {
		return Page{}, pageErr(404, locale.Pick("No such project", "Нет такого проекта"))
	}
	p, err := ResolvePage(m, ref)
	if err != nil || p.DefaultDevice == device {
		return p, err
	}
	meta := l.readMeta(id)
	items, _ := get(meta, "boards").([]any)
	if len(parseBoards(items)) == 0 {
		boards := make([]Board, 0, len(m.Pages))
		for _, page := range m.Pages {
			boards = append(boards, boardOfPage(page))
		}
		items = boardsValue(boards)
	}
	found := false
	for _, item := range items {
		row, ok := item.(*jsvalue.Object)
		if !ok || ParseBoardPath(get(row, "path")) != p.File {
			continue
		}
		found = true
		if device == "" {
			row.Delete("defaultDevice")
		} else {
			row.Set("defaultDevice", device)
		}
	}
	p.DefaultDevice = device
	if !found {
		items = append(items, boardsValue([]Board{boardOfPage(p)})...)
	}
	meta.Set("boards", items)
	if err := l.writeMeta(id, meta); err != nil {
		return Page{}, err
	}
	l.listing.invalidatePath(id)
	return p, nil
}

func pageDeviceOf(o *jsvalue.Object) string {
	device := o.String("defaultDevice")
	if validPageDevice(device) {
		return device
	}
	return ""
}
