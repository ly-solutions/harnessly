package dot

import (
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// An exact object URL is a search key and a hint for choosing a read.
// Never follow it, send it to a new service or infer permission from its host.
type objectLink struct {
	path, collection, singular string
}

var (
	objectCollection = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{2,62}$`)
	objectNumber     = regexp.MustCompile(`^[0-9]{1,32}$`)
	propertyKey      = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,70}$`)
)

func exactObjectLink(query string) objectLink {
	q := strings.TrimSpace(query)
	if len(q) > 420 || !(strings.HasPrefix(q, "https://") || strings.HasPrefix(q, "http://")) || strings.ContainsAny(q, "?#\\") || strings.IndexFunc(q, unicode.IsSpace) >= 0 {
		return objectLink{}
	}
	u, err := url.Parse(q)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawPath != "" || strings.Contains(u.Path, "//") {
		return objectLink{}
	}
	components := strings.Split(strings.TrimSuffix(u.Path, "/"), "/")
	if len(components) < 3 || !objectNumber.MatchString(components[len(components)-1]) {
		return objectLink{}
	}
	collection := strings.ToLower(components[len(components)-2])
	if !objectCollection.MatchString(collection) {
		return objectLink{}
	}
	singular := strings.TrimSuffix(collection, "s")
	if strings.HasSuffix(collection, "ies") {
		singular = strings.TrimSuffix(collection, "ies") + "y"
	}
	return objectLink{strings.TrimSuffix(q, "/"), collection, singular}
}

// A schema may call the argument booking_id, bookingId or booking-id.
// All three are stronger than words from unrelated parts of the URL.
func (l objectLink) argument(schema json.RawMessage) string {
	if l.path == "" || len(schema) == 0 {
		return ""
	}
	var shape struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &shape) != nil {
		return ""
	}
	normalize := func(s string) string {
		return strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(s, "_", ""), "-", ""))
	}
	want := normalize(l.singular) + "id"
	var keys []string
	for key := range shape.Properties {
		if propertyKey.MatchString(key) && normalize(key) == want {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	return keys[0]
}

// Do not match object 12 to 120, or to a URL nested in a redirect.
func (l objectLink) index(s string) int {
	if l.path == "" {
		return -1
	}
	boundary := func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(`<>[](){}"',;«»|`, r) }
	for start := 0; start < len(s); {
		i := strings.Index(s[start:], l.path)
		if i < 0 {
			break
		}
		i += start
		end := i + len(l.path)
		prev, _ := utf8.DecodeLastRuneInString(s[:i])
		next, _ := utf8.DecodeRuneInString(s[end:])
		if next == '/' {
			end++
			next, _ = utf8.DecodeRuneInString(s[end:])
		}
		if (i == 0 || boundary(prev)) && (end == len(s) || boundary(next) || next == '?' || next == '#' || next == '.' && end+1 == len(s)) {
			return i
		}
		start = i + len(l.path)
	}
	return -1
}

// A digest can mention several tickets. Its only safe excerpt for a
// single-ticket search is the link itself. Ask for the original record.
func (l objectLink) excerpt(body string) (string, bool) {
	pos := l.index(body)
	if pos < 0 {
		return "", false
	}
	lower := strings.ToLower(body)
	if strings.Count(lower, "https://")+strings.Count(lower, "http://") > 1 {
		return l.path, true
	}
	before := []rune(body[:pos])
	if len(before) > 110 {
		before = before[len(before)-110:]
	}
	tail := body[pos+len(l.path):]
	if strings.HasPrefix(tail, "?") || strings.HasPrefix(tail, "#") || strings.HasPrefix(tail, "/?") || strings.HasPrefix(tail, "/#") {
		tail = ""
	}
	return clip(strings.Join(strings.Fields(string(before)+l.path+tail), " "), 550), false
}
