package dot

import (
	"strings"
	"unicode"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// Keep only a potential destination for the duration of a single query.
// Neither the other objects nor their content become search hits.
type collectionRooms struct {
	first map[string]string
	hint  ReadOption
}

func (r *collectionRooms) observe(req SearchRequest, target objectLink, e eventbus.Event, text string) {
	if r.hint.Connection != "" || target.path == "" || e.Type != "chat.message" {
		return
	}
	// Match the complete scheme, host, tenant and path, never a service
	// name, a generic noun or a hostname in somebody else's query string.
	prefix := target.path[:strings.LastIndexByte(target.path, '/')+1]
	if !strings.Contains(text, prefix) {
		return
	}
	read, ok := localSearchOption(req, e)
	if !ok {
		return
	}
	key := read.Connection + "\x00" + read.Chat
	for _, field := range strings.FieldsFunc(text, func(ch rune) bool {
		return unicode.IsSpace(ch) || strings.ContainsRune(`<>[](){}"',;«»|`, ch)
	}) {
		tail, ok := strings.CutPrefix(field, prefix)
		if !ok {
			continue
		}
		tail, _, _ = strings.Cut(tail, "?")
		tail, _, _ = strings.Cut(tail, "#")
		tail = strings.TrimSuffix(strings.TrimSuffix(tail, "."), "/")
		if !objectNumber.MatchString(tail) {
			continue
		}
		id := strings.TrimLeft(tail, "0")
		if id == "" || id == strings.TrimLeft(target.path[len(prefix):], "0") {
			continue
		}
		if r.first == nil {
			r.first = map[string]string{}
		}
		if r.first[key] == "" {
			r.first[key] = id
		} else if r.first[key] != id {
			read.Basis = "related_collection"
			read.Description = "В чате встречались ссылки на другие объекты этого раздела. По искомому объекту совпадений пока нет. Проверь полную ссылку через harnessly connector read с этим id, search, chat и q. Соседние записи и общая сводка не подтверждают результат."
			r.hint = read
			return
		}
	}
}
