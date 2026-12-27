package preview

import (
	"html"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/preview/weburl"
)

// Pages the runtime answers inside a slot frame by itself: errors, the cross-origin redirect offer and the stand
// sign-in.

// Keep the decimal entity spelling used by the preview pages.
var decimalEntities = strings.NewReplacer("&amp;", "&#38;", "&lt;", "&#60;", "&gt;", "&#62;")

func escapeHTML(v string) string { return decimalEntities.Replace(html.EscapeString(v)) }

const pageStyle = "body{margin:0;padding:16px;box-sizing:border-box;text-align:center;min-height:100vh;display:grid;place-items:center;font:15px/1.5 system-ui,sans-serif;background:#f7f7f8;color:#1c1c1f}a,button{font:inherit;color:inherit}button{margin-right:12px;padding:6px 14px;border-radius:6px;border:1px solid currentColor;background:none;cursor:pointer}@media (prefers-color-scheme:dark){body{background:#121214;color:#ececef}}"

func layout(title, body string) string {
	return `<!doctype html><html lang="` + locale.Pick("en", "ru") + `"><head><meta charset="utf-8"><meta name="robots" content="noindex"><title>` + escapeHTML(title) +
		`</title><style>` + pageStyle + `</style></head><body>` + body + `</body></html>`
}

func statusPage(status int, text string) string {
	return layout(locale.Pick("Preview · ", "Превью · ")+strconv.Itoa(status), "<p>"+escapeHTML(text)+"</p>")
}

// failedPage: the site could not be fetched through the proxy (a reset, a timeout, a certificate). Inside a slot frame
// the page tells the preview island as it loads (tk:failed), so the island can open the site in the machine's own
// browser instead; on its own it is the status page.
func failedPage(status int, text, parentOrigin, nonce string) string {
	if parentOrigin == "" {
		return statusPage(status, text)
	}
	script := `<script nonce="` + nonce + `">(function () {
  var note = document.getElementById('tk-failed');
  var parentOrigin = note.getAttribute('data-parent');
  var ancestors = location.ancestorOrigins;
  if (window.parent === window || (ancestors && ancestors.length && ancestors[0] !== parentOrigin)) return;
  window.parent.postMessage({ type: 'tk:failed', status: Number(note.getAttribute('data-status')), text: note.textContent }, parentOrigin);
})();</script>`
	return layout(locale.Pick("Preview · ", "Превью · ")+strconv.Itoa(status), `<p id="tk-failed" data-status="`+strconv.Itoa(status)+`" data-parent="`+escapeHTML(parentOrigin)+`">`+escapeHTML(text)+`</p>`+script)
}

// offerPage: the site redirects to another origin. The runtime never follows it: the page tells the preview island as
// it loads (tk:redirect; the island follows a hop between its own sites, a sign-in say) and asks it on a press to
// open that origin as a new target (tk:open), which goes through the same checks again.
func offerPage(u *weburl.URL, parentOrigin, nonce, pathSlot string) string {
	button, script := "", ""
	if parentOrigin != "" {
		// An opaque frame has no origin to identify it. Echo its slot only to its own parent.
		attr, field := "", ""
		if pathSlot != "" {
			attr = ` data-slot="` + escapeHTML(pathSlot) + `"`
			field = "slot: button.getAttribute('data-slot'), "
		}
		button = `<button type="button" id="tk-open" hidden` + attr + ` data-url="` + escapeHTML(u.Href()) + `" data-parent="` + escapeHTML(parentOrigin) + `">` + locale.Pick("Open in preview", "Открыть в превью") + `</button>`
		script = `<script nonce="` + nonce + `">(function () {
  var button = document.getElementById('tk-open');
  var parentOrigin = button.getAttribute('data-parent');
  var ancestors = location.ancestorOrigins;
  if (window.parent === window || (ancestors && ancestors.length && ancestors[0] !== parentOrigin)) return;
  button.hidden = false;
  window.parent.postMessage({ type: 'tk:redirect', ` + field + `url: button.getAttribute('data-url') }, parentOrigin);
  button.addEventListener('click', function () { window.parent.postMessage({ type: 'tk:open', ` + field + `url: button.getAttribute('data-url') }, parentOrigin); });
})();</script>`
	}
	return layout(locale.Pick("Preview · redirect", "Превью · переход"), `<div><p>`+locale.Pick("The site redirects to ", "Сайт перенаправляет на ")+escapeHTML(u.Origin())+`</p><p>`+button+`<a href="`+escapeHTML(u.Href())+
		`" target="_blank" rel="noopener noreferrer">`+locale.Pick("Open in a new tab", "Открыть в новой вкладке")+`</a></p></div>`+script)
}

func offerPolicy(nonce string) string {
	return "default-src 'none'; style-src 'unsafe-inline'; script-src 'nonce-" + nonce + "'; base-uri 'none'; form-action 'none'"
}

// signInPage: a stand answered with the way to its sign-in, which the slot never follows; the island signs the person
// in in their browser.
func signInPage(signInURL, parentOrigin, nonce string) string {
	parent, hint, script := "", "", ""
	if parentOrigin != "" {
		parent = ` data-parent="` + escapeHTML(parentOrigin) + `"`
		hint = `<p id="tk-sign-in-hint" hidden>` + locale.Pick("Press \"Sign in\" above the page: it will refresh after you sign in.", "Нажмите «Войти» над страницей: после входа она обновится.") + `</p>`
		script = `<script nonce="` + nonce + `">(function () {
  var link = document.getElementById('tk-sign-in');
  var parentOrigin = link.getAttribute('data-parent');
  var ancestors = location.ancestorOrigins;
  if (window.parent === window || (ancestors && ancestors.length && ancestors[0] !== parentOrigin)) return;
  link.hidden = true;
  document.getElementById('tk-sign-in-hint').hidden = false;
  window.addEventListener('message', function (event) {
    if (event.source !== window.parent || event.origin !== parentOrigin || !event.data || event.data.type !== 'tk:ping') return;
    window.parent.postMessage({ type: 'tk:sign-in' }, parentOrigin);
  });
})();</script>`
	}
	return layout(locale.Pick("Preview · sign-in", "Превью · вход"), `<div><p>`+signInRequired.String()+`</p>`+hint+`<p><a id="tk-sign-in"`+parent+` href="`+escapeHTML(signInURL)+
		`" target="_blank" rel="noopener noreferrer">`+locale.Pick("Sign in", "Войти")+`</a></p></div>`+script)
}

// bridgeTag is the script element of the page's bridge: the parent it talks to, the target's cookie tag, and the
// DevTools conditions as JSON so it applies them from the first request on.
func bridgeTag(parentOrigin, cookieTag string, devtoolsJSON string, hasDevtools bool) string {
	return bridgeTagAt("", parentOrigin, cookieTag, devtoolsJSON, hasDevtools, "")
}

// bridgeTagAt is the bridge's tag of a slot by path: its script under the slot's prefix, and the prefix of the
// document (the slot's, or a neighbour's under it) for the bridge to take off the page's address and put on the
// root-absolute ones the page builds.
func bridgeTagAt(prefix, parentOrigin, cookieTag string, devtoolsJSON string, hasDevtools bool, version string) string {
	conditions := ""
	if version != "" {
		conditions += ` data-watch="` + escapeHTML(version) + `"`
	}
	if hasDevtools {
		conditions += ` data-devtools="` + escapeHTML(devtoolsJSON) + `"`
	}
	if prefix != "" {
		conditions += ` data-prefix="` + escapeHTML(prefix) + `"`
	}
	return `<script src="` + prefix + BridgePath + `" data-parent="` + escapeHTML(parentOrigin) + `" data-tag="` + escapeHTML(cookieTag) + `"` + conditions + `></script>`
}

// WritePage answers with one of the runtime's own status pages: a slot listener's refusals look like the proxy's.
func WritePage(w http.ResponseWriter, status int, text string) {
	writePageHeaders(w.Header())
	w.WriteHeader(status)
	_, _ = io.WriteString(w, statusPage(status, text))
}
