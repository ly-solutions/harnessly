package design

import (
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// SitePages is the people's side of the page commands («Макет» → «Страницы»): POST {artifact, action, page?,
// title?} with action create (title), duplicate (page, title?: a variant of it, as `design page create --variant-of`),
// rename (page, title), device (page, device id, empty to clear), design-device (device id for every page that names
// none, empty to clear) or remove (page); GET ?artifact= (view) is {defaultDevice} of the design. A page is named by its file, id or title, as in the agents' commands
// (CLIPages); the answer is {ok, page}. Whoever may edit the project may do it; the machine does it, not the hub (a
// removed page goes to the library's trash).
func (a *API) SitePages(r *http.Request) Answer {
	min := RoleEdit
	if r.Method == http.MethodGet {
		min = RoleView
	}
	body, id, no := a.deckGuarded(r, min, http.MethodGet, http.MethodPost)
	if no != nil {
		return *no
	}
	h := noStore()
	type designDevice struct {
		OK            bool   `json:"ok"`
		DefaultDevice string `json:"defaultDevice"`
	}
	if r.Method == http.MethodGet {
		device := ""
		if m := a.L.ReadModel(id); m != nil {
			device = m.Meta.DefaultDevice
		}
		return JSON(r, http.StatusOK, designDevice{true, device}, h)
	}
	page, _ := strField(body, "page")
	title, _ := strField(body, "title")
	title = strings.TrimSpace(title)
	answer := func(p Page, err error) Answer {
		if err != nil {
			if pe, ok := err.(*PageError); ok {
				return JSON(r, pe.Status, errorBody(pe.Msg), h)
			}
			a.warn("design site pages", err)
			return JSON(r, http.StatusInternalServerError, errorBody(locale.Pick("Could not change the pages", "Не удалось изменить страницы")), h)
		}
		return JSON(r, http.StatusOK, struct {
			OK   bool `json:"ok"`
			Page Page `json:"page"`
		}{true, p}, h)
	}
	need := func(what ...string) *Answer {
		for _, v := range what {
			if v == "" {
				ans := JSON(r, http.StatusBadRequest, errorBody(locale.Pick("page and title are expected", "Нужны page и title")), h)
				return &ans
			}
		}
		return nil
	}
	switch Field(body, "action") {
	case "create":
		if no := need(title); no != nil {
			return *no
		}
		return answer(a.L.CreatePage(id, PageSpec{Title: title}))
	case "duplicate":
		if no := need(page); no != nil {
			return *no
		}
		if title == "" {
			m, err := a.L.requireModel(id)
			if err != nil {
				return answer(Page{}, err)
			}
			base, err := ResolvePage(m, page)
			if err != nil {
				return answer(Page{}, err)
			}
			title = base.Title + locale.Pick(" (variant)", " (вариант)")
		}
		return answer(a.L.CreatePage(id, PageSpec{Title: title, VariantOf: page}))
	case "device":
		device, ok := strField(body, "device")
		if !ok || page == "" {
			return answer(Page{}, pageErr(400, locale.Pick("A page and device are required", "Укажите страницу и устройство")))
		}
		return answer(a.L.SetPageDevice(id, page, device))
	case "design-device":
		device, ok := strField(body, "device")
		if !ok {
			return answer(Page{}, pageErr(400, locale.Pick("A device is required", "Укажите устройство")))
		}
		meta, err := a.L.SetProjectDevice(id, device)
		if err != nil {
			return answer(Page{}, err)
		}
		return JSON(r, http.StatusOK, designDevice{true, meta.DefaultDevice}, h)
	case "rename":
		if no := need(page, title); no != nil {
			return *no
		}
		return answer(a.L.RenamePage(id, page, &title, nil))
	case "remove":
		if no := need(page); no != nil {
			return *no
		}
		return answer(a.L.RemovePage(id, page))
	case "reorder":
		raw := body.Array("pages")
		refs := make([]string, 0, len(raw))
		for _, item := range raw {
			if s, ok := item.(string); ok && s != "" {
				refs = append(refs, s)
			}
		}
		if len(refs) == 0 {
			return JSON(r, http.StatusBadRequest, errorBody(locale.Pick("pages list is expected", "Нужен список pages")), h)
		}
		if err := a.L.ReorderPages(id, refs); err != nil {
			return answer(Page{}, err)
		}
		return JSON(r, http.StatusOK, struct {
			OK bool `json:"ok"`
		}{true}, h)
	}
	return JSON(r, http.StatusBadRequest, errorBody(locale.Pick("Unknown action: create, duplicate, rename, device, remove or reorder", "Неизвестное действие: create, duplicate, rename, device, remove или reorder")), h)
}
