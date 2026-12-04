package widgetcatalog

import (
	_ "embed"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The W2xx codes check a widget an agent wrote itself (harnessly widget render, a side widget's --html/--css): it must
// be drawn with the host's tokens, so it follows the theme, light and dark, and looks like the rest of the interface
// A tree of primitives never needs them: it names no colour at all.
const (
	CodeColor      = "W201" // a colour written out instead of a token
	CodeInline     = "W202" // an inline style attribute
	CodeToken      = "W203" // a var() of a token the host does not have
	CodeFont       = "W204" // a font family of its own
	CodeFixedSize  = "W205" // a fixed width wider than the narrowest card (320 px)
	CodeInlineCode = "W206" // an inline script or an on* handler in the markup
)

//go:embed tokens.gen.txt
var tokensTxt string

var knownTokens = func() map[string]bool {
	m := map[string]bool{}
	for _, t := range strings.Fields(tokensTxt) {
		m[t] = true
	}
	return m
}()

// Tokens are the custom properties a widget's own page may name, sorted.
func Tokens() []string { return strings.Fields(tokensTxt) }

// KnownToken says whether a widget's page has the custom property name (with its leading --).
func KnownToken(name string) bool { return knownTokens[name] }

var (
	styleInline    = regexp.MustCompile(`(?i)<[a-z][^>]*\sstyle\s*=`)
	styleBlock     = regexp.MustCompile(`(?is)<style[^>]*>(.*?)</style>`)
	styleColor     = regexp.MustCompile(`(?i)(#[0-9a-f]{3,8}\b|\b(rgba?|hsla?|oklch|oklab|lab|lch|color-mix)\()`)
	styleNamed     = regexp.MustCompile(`(?i)(?:^|[\s:,])(white|black|red|green|blue|gray|grey|orange|yellow|purple|pink)\b`)
	styleColorDecl = regexp.MustCompile(`(?i)(?:^|[;{\s])(color|background(?:-color)?|border(?:-[a-z]+)?-?color|border|fill|stroke|outline|box-shadow)\s*:([^;{}]*)`)
	styleVarUse    = regexp.MustCompile(`var\(\s*(--[A-Za-z0-9_-]+)`)
	styleVarFall   = regexp.MustCompile(`var\([^()]*(\([^()]*\)[^()]*)*\)`)
	styleOwnProp   = regexp.MustCompile(`(--[A-Za-z0-9_-]+)\s*:([^;{}]*)`)
	styleComment   = regexp.MustCompile(`(?s)/\*.*?\*/`)
	styleFont      = regexp.MustCompile(`(?i)font-family\s*:([^;{}]*)`)
	styleWidth     = regexp.MustCompile(`(?i)(?:^|[;{\s])(width|min-width)\s*:\s*(\d+(?:\.\d+)?)px`)
	inlineScript   = regexp.MustCompile(`(?is)<script(?:\s[^>]*)?>\s*\S`)
	onHandler      = regexp.MustCompile(`(?i)<[a-z][^>]*\son[a-z]+\s*=`)
)

// CheckStyle reads a widget's own markup and style for what keeps it off the design: each finding with the line.
func CheckStyle(html, css string) []Error {
	var errs []Error
	add := func(code, where string, line int, msg string) {
		errs = append(errs, Error{code, fmt.Sprintf("%s:%d", where, line), msg})
	}
	lineOf := func(s string, at int) int { return strings.Count(s[:at], "\n") + 1 }
	html = styleComment.ReplaceAllStringFunc(html, blankKeep)
	for _, loc := range styleInline.FindAllStringIndex(html, -1) {
		add(CodeInline, "html", lineOf(html, loc[0]), "an inline style attribute: put it in a class of the css (with tokens)")
	}
	for _, loc := range onHandler.FindAllStringIndex(html, -1) {
		add(CodeInlineCode, "html", lineOf(html, loc[0]), "an on* handler in the markup: the page takes no inline script, bind it in the js")
	}
	for _, loc := range inlineScript.FindAllStringIndex(html, -1) {
		add(CodeInlineCode, "html", lineOf(html, loc[0]), "an inline <script>: put the script in the js")
	}
	sheets := []struct {
		where, text string
		base        int
	}{{"css", css, 0}}
	for _, m := range styleBlock.FindAllStringSubmatchIndex(html, -1) {
		sheets = append(sheets, struct {
			where, text string
			base        int
		}{"html", html[m[2]:m[3]], lineOf(html, m[2]) - 1})
	}
	// Custom properties the widget sets itself are its own: var() of them is no unknown token.
	own := map[string]bool{}
	for _, s := range sheets {
		for _, m := range styleOwnProp.FindAllStringSubmatch(s.text, -1) {
			own[m[1]] = true
		}
	}
	for _, s := range sheets {
		text := styleComment.ReplaceAllStringFunc(s.text, blankKeep)
		at := func(i int) int { return s.base + lineOf(text, i) }
		for _, m := range styleVarUse.FindAllStringSubmatchIndex(text, -1) {
			name := text[m[2]:m[3]]
			if !own[name] && !KnownToken(name) {
				add(CodeToken, s.where, at(m[0]), fmt.Sprintf("%s is no token of the host: harnessly widget catalog tokens lists them", name))
			}
		}
		// A token's own default (--x: #fff) is the token, not a colour written out; a var(--x, #fff) fallback is taken out.
		plain := styleOwnProp.ReplaceAllStringFunc(text, blankKeep)
		plain = styleVarFall.ReplaceAllStringFunc(plain, blankKeep)
		for _, m := range styleColorDecl.FindAllStringSubmatchIndex(plain, -1) {
			value := plain[m[4]:m[5]]
			if c := styleColor.FindString(value); c != "" {
				add(CodeColor, s.where, at(m[0]), fmt.Sprintf("a colour written out (%s): use a token (var(--t-…)) so the widget follows the theme", strings.TrimSuffix(c, "(")))
			} else if c := styleNamed.FindStringSubmatch(value); c != nil {
				add(CodeColor, s.where, at(m[0]), fmt.Sprintf("a colour written out (%s): use a token (var(--t-…)) so the widget follows the theme", c[1]))
			}
		}
		for _, m := range styleFont.FindAllStringSubmatchIndex(plain, -1) {
			v := strings.TrimSpace(plain[m[2]:m[3]])
			if v != "" && v != "inherit" && !strings.HasPrefix(v, "var(") {
				add(CodeFont, s.where, at(m[0]), "a font of its own: the widget inherits the interface's font")
			}
		}
		for _, m := range styleWidth.FindAllStringSubmatchIndex(plain, -1) {
			var px float64
			_, _ = fmt.Sscan(plain[m[4]:m[5]], &px)
			if px > 320 {
				add(CodeFixedSize, s.where, at(m[0]), fmt.Sprintf("a fixed %s of %gpx: a card may be 320px wide, use max-width or %%", plain[m[2]:m[3]], px))
			}
		}
	}
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].Code < errs[j].Code })
	return errs
}

// blankKeep keeps the newlines of what it drops, so the line numbers after it stay right.
func blankKeep(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, s)
}
