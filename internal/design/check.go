package design

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

// The check the design tool runs after each change: every board opened in a headless browser of this machine as a
// desktop and as a phone, its console errors, exceptions and failed requests collected, an empty page caught and a
// screenshot taken. The report and the screenshots stay next to the design (.check/); the panel shows them and an
// agent reads them. The browser is driven through the DevTools pipe: no port, no extra package.

type checkView struct {
	ID            string
	Width, Height int
	Mobile        bool
}

var checkViews = []checkView{{"desktop", 1440, 900, false}, {"phone", 390, 844, true}}

const (
	statusOK      = "ok"
	statusWarning = "warning"
	statusError   = "error"
	statusBlank   = "blank"
)

// CheckShot is one view of a board.
type CheckShot struct {
	View       string  `json:"view"`
	Status     string  `json:"status"`
	Screenshot *string `json:"screenshot"`
	// Tiles are the page below its first screen, from the top down; none for a page of one screen.
	Tiles          []string `json:"tiles,omitempty"`
	Errors         []string `json:"errors"`
	FailedRequests []string `json:"failedRequests"`
	Ms             int64    `json:"ms"`
}

type CheckBoard struct {
	Title  string      `json:"title"`
	Path   string      `json:"path"`
	Status string      `json:"status"`
	Shots  []CheckShot `json:"shots"`
	// Findings and Facts are a deck slide's (decklint.go); absent on any other board.
	Findings []SlideFinding `json:"findings,omitempty"`
	Facts    *slideFacts    `json:"facts,omitempty"`
}

// CheckReport is a design's check, filling while it runs.
type CheckReport struct {
	Artifact   string       `json:"artifact"`
	StartedAt  int64        `json:"startedAt"`
	FinishedAt *int64       `json:"finishedAt"`
	Done       int          `json:"done"`
	Total      int          `json:"total"`
	Boards     []CheckBoard `json:"boards"`
	Cover      *string      `json:"cover"`
	Failure    *string      `json:"failure"`
	// Deck is what is wrong with a deck's slides taken together, Sheet the picture of them all.
	Deck  []SlideFinding `json:"deck,omitempty"`
	Sheet *string        `json:"sheet,omitempty"`
}

func (r *CheckReport) copy() *CheckReport {
	c := *r
	c.Boards = append([]CheckBoard{}, r.Boards...)
	return &c
}

const (
	checkLoadTimeout = 20 * time.Second
	checkSettle      = 1200 * time.Millisecond
	blankRetries     = 4
	blankRetryWait   = time.Second
	clickLimit       = 12
	clickSettle      = 250 * time.Millisecond
	checkTabs        = 4
	maxLines         = 12
	maxLine          = 400
	reportName       = "report.json"
)

var chromeCandidates = []string{"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable", "/usr/bin/chromium", "/usr/bin/chromium-browser",
	"/snap/bin/chromium", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium"}

// chromeNames are looked up on PATH when none of the usual places has a browser.
var chromeNames = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"}

// checkState is a library's running checks and the order of its report saves.
type checkState struct {
	mu      sync.Mutex
	running map[string]*CheckReport
	saves   map[string]*sync.Mutex
}

var checkStates sync.Map

func (l *Library) checks() *checkState {
	if s, ok := checkStates.Load(l); ok {
		return s.(*checkState)
	}
	s, _ := checkStates.LoadOrStore(l, &checkState{running: map[string]*CheckReport{}, saves: map[string]*sync.Mutex{}})
	return s.(*checkState)
}

// libraryBase is where the library's server is reached; tests point it elsewhere.
var libraryBase = func(l *Library) (string, error) {
	port, err := l.EnsureServer()
	if err != nil {
		return "", err
	}
	return "http://127.0.0.1:" + strconv.Itoa(port), nil
}

func (l *Library) CheckDir(ref string) string { return filepath.Join(l.ArtifactDir(ref), ".check") }

var lineSpace = regexp.MustCompile(jscompat.SpaceClass + `+`)

// line is a reported text on one line, cut to 400 units.
func line(s string) string {
	return jscompat.Slice(jscompat.Trim(lineSpace.ReplaceAllString(s, " ")), maxLine)
}

func pushLine(list *[]string, v string) {
	if v == "" || len(*list) >= maxLines {
		return
	}
	for _, x := range *list {
		if x == v {
			return
		}
	}
	*list = append(*list, v)
}

// worstStatus: an error beats an empty page, which beats a warning.
func worstStatus(statuses []string) string {
	has := map[string]bool{}
	for _, s := range statuses {
		has[s] = true
	}
	switch {
	case has[statusError]:
		return statusError
	case has[statusBlank]:
		return statusBlank
	case has[statusWarning]:
		return statusWarning
	}
	return statusOK
}

// shotStatus: errors make a shot red, a failed request alone only yellow.
func shotStatus(errs, failed []string, blank bool) string {
	switch {
	case len(errs) > 0:
		return statusError
	case blank:
		return statusBlank
	case len(failed) > 0:
		return statusWarning
	}
	return statusOK
}

func (l *Library) findChrome() string {
	for _, c := range append([]string{l.cfg.Chrome, os.Getenv("RUNTIME_DESIGN_CHROME")}, chromeCandidates...) {
		if c != "" {
			if _, err := os.Stat(c); err == nil {
				return c
			}
		}
	}
	for _, name := range chromeNames {
		if p := lookPathOr(name); p != "" {
			return p
		}
	}
	return ""
}

type browser struct {
	cmd     *exec.Cmd
	cdp     *cdpPipe
	profile string
	exited  chan struct{}
}

func (l *Library) launchBrowser(bin string) (*browser, error) {
	profile, err := os.MkdirTemp("", l.cfg.Texts.Tag+"-check-")
	if err != nil {
		return nil, err
	}
	toChrome, ours, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(profile)
		return nil, err
	}
	theirs, fromChrome, err := os.Pipe()
	if err != nil {
		_ = toChrome.Close()
		_ = ours.Close()
		_ = os.RemoveAll(profile)
		return nil, err
	}
	args := []string{"--headless=new", "--remote-debugging-pipe", "--user-data-dir=" + profile, "--no-first-run", "--no-default-browser-check",
		"--disable-dev-shm-usage", "--hide-scrollbars", "--mute-audio", "--lang=ru-RU",
		// every tab draws: a video render shoots several at once, and a tab in the background would stop drawing and
		// leave its screenshot waiting
		"--disable-background-timer-throttling", "--disable-renderer-backgrounding", "--disable-backgrounding-occluded-windows"}
	// RUNTIME_DESIGN_CHROME_ARGS adds the browser's switches a machine needs, such as --no-sandbox in a container
	// that gives no user namespaces to an unprivileged user (the image sets it).
	if l.cfg.Offline {
		args = append(args, "--proxy-server=http://127.0.0.1:9", "--proxy-bypass-list=127.0.0.1;localhost;[::1]",
			"--force-webrtc-ip-handling-policy=disable_non_proxied_udp", "--webrtc-ip-handling-policy=disable_non_proxied_udp")
	}
	args = append(append(args, strings.Fields(os.Getenv("RUNTIME_DESIGN_CHROME_ARGS"))...), "about:blank")
	cmd := exec.Command(bin, args...)
	cmd.ExtraFiles = []*os.File{toChrome, fromChrome}
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{toChrome, ours, theirs, fromChrome} {
			_ = f.Close()
		}
		_ = os.RemoveAll(profile)
		return nil, err
	}
	_ = toChrome.Close()
	_ = fromChrome.Close()
	b := &browser{cmd: cmd, profile: profile, exited: make(chan struct{}), cdp: newCDPPipe(ours, theirs)}
	go func() {
		_ = cmd.Wait()
		_ = theirs.Close()
		close(b.exited)
	}()
	return b, nil
}

func (b *browser) close() {
	done := make(chan struct{})
	go func() {
		_, _ = b.cdp.send("Browser.close", nil, "")
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
	b.cdp.close(fmt.Errorf("CDP closed"))
	select {
	case <-b.exited:
	case <-time.After(3 * time.Second):
	}
	if b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	// The browser's helpers may still be flushing the profile a moment after it is gone.
	for i := 0; i < 6; i++ {
		if os.RemoveAll(b.profile) == nil {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

const dropBar = `document.querySelectorAll('[data-tk-library-bar]').forEach((node) => node.remove())`

var (
	mediaNodes  = map[string]bool{"IMG": true, "svg": true, "SVG": true, "CANVAS": true, "VIDEO": true}
	silentNodes = map[string]bool{"SCRIPT": true, "STYLE": true, "TEMPLATE": true, "NOSCRIPT": true, "HEAD": true}
)

// pageContent counts the text and media of a whole page, through every shadow root and frame: an empty page after
// loading is a blank board, however quietly it failed.
func pageContent(root map[string]any) (text, media int) {
	var walk func(n map[string]any)
	walk = func(n map[string]any) {
		name, _ := n["nodeName"].(string)
		if silentNodes[name] {
			return
		}
		if t, _ := n["nodeType"].(float64); t == 3 {
			if v, ok := n["nodeValue"].(string); ok {
				text += jscompat.Len(jscompat.Trim(v))
			}
		}
		if mediaNodes[name] {
			media++
		}
		for _, key := range []string{"shadowRoots", "children"} {
			if arr, ok := n[key].([]any); ok {
				for _, c := range arr {
					if m, ok := c.(map[string]any); ok {
						walk(m)
					}
				}
			}
		}
		if doc, ok := n["contentDocument"].(map[string]any); ok {
			walk(doc)
		}
	}
	walk(root)
	return text, media
}

//go:embed check_hit.js
var clickPrepare string

// clickInput sends browser input to the point the page just hit-tested. No forced
// activation: a control must actually receive the resulting trusted click.
func clickInput(cdp *cdpPipe, session string, mobile bool, x, y float64) error {
	if mobile {
		points := []any{map[string]any{"x": x, "y": y}}
		if _, err := cdp.send("Input.dispatchTouchEvent", map[string]any{"type": "touchStart", "touchPoints": points}, session); err != nil {
			return err
		}
		_, err := cdp.send("Input.dispatchTouchEvent", map[string]any{"type": "touchEnd", "touchPoints": []any{}}, session)
		return err
	}
	for _, event := range []string{"mousePressed", "mouseReleased"} {
		if _, err := cdp.send("Input.dispatchMouseEvent", map[string]any{
			"type": event, "x": x, "y": y, "button": "left", "clickCount": 1,
		}, session); err != nil {
			return err
		}
	}
	return nil
}

// shotErrors is the error list a shot's event handler and its clicks share.
type shotErrors struct {
	mu   sync.Mutex
	errs []string
}

func (s *shotErrors) push(v string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pushLine(&s.errs, v)
}

func (s *shotErrors) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.errs)
}

func (s *shotErrors) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.errs...)
}

// clickThrough checks reachability before changing the board. Split the old action
// budget between desktop and phone, keeping up to clickLimit hit tests in each view.
func clickThrough(cdp *cdpPipe, session string, mobile bool, errs *shotErrors) {
	eval := func(expr string) (any, error) {
		res, err := cdp.send("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, session)
		if err != nil {
			return nil, err
		}
		r, _ := res["result"].(map[string]any)
		if res["exceptionDetails"] != nil || r == nil {
			return nil, fmt.Errorf("%s", locale.Pick("Cannot check controls", "Не удалось проверить элементы управления"))
		}
		return r["value"], nil
	}
	// The capture is complete. Block requests from the probe, including local
	// writes, then restore the tab for the next navigation.
	if _, err := cdp.send("Network.setBlockedURLs", map[string]any{"urls": []string{"*"}}, session); err != nil {
		errs.push(line(err.Error()))
		return
	}
	defer func() {
		if _, err := cdp.send("Network.setBlockedURLs", map[string]any{"urls": []string{}}, session); err != nil {
			errs.push(line(locale.Pick("Could not restore requests after the check: ", "Не удалось восстановить запросы после проверки: ") + err.Error()))
		}
	}()
	value, err := eval(clickPrepare + "(" + strconv.Itoa(clickLimit) + ")")
	if err != nil {
		errs.push(line(err.Error()))
		return
	}
	controls, _ := value.([]any)
	left := clickLimit / 2
	for i, entry := range controls {
		control, _ := entry.(map[string]any)
		label, _ := control["label"].(string)
		prefix := locale.Pick("click \""+label+"\": ", "клик «"+label+"»: ")
		if control["blocked"] == true {
			errs.push(line(prefix + locale.Pick("the control is covered or cannot receive pointer events", "элемент перекрыт или не принимает нажатия")))
			continue
		}
		if left == 0 || control["safe"] != true {
			continue
		}
		v, err := eval(fmt.Sprintf("window.__tkCheck.aim(%d)", i))
		if err != nil {
			errs.push(line(prefix + err.Error()))
			return
		}
		pos, _ := v.(map[string]any)
		x, okX := pos["x"].(float64)
		y, okY := pos["y"].(float64)
		if !okX || !okY {
			continue // an earlier action hid, covered or replaced the control
		}
		left--
		before := errs.len()
		if err := clickInput(cdp, session, mobile, x, y); err != nil {
			errs.push(line(prefix + err.Error()))
			return
		}
		time.Sleep(clickSettle)
		result, err := eval("window.__tkCheck.finish()")
		if err != nil {
			errs.push(line(prefix + err.Error()))
			return
		}
		switch result {
		case "missed":
			errs.push(locale.Pick("the control did not receive the click", "нажатие не дошло до элемента"))
		case "panel":
			errs.push(locale.Pick("the tab did not show its panel", "вкладка не показала свою панель"))
		}
		errs.mu.Lock()
		for at := before; at < len(errs.errs); at++ {
			errs.errs[at] = line(prefix + errs.errs[at])
		}
		errs.mu.Unlock()
	}
}

type shotView struct {
	Width, Height int
	Mobile        bool
}

type shotResult struct {
	Status         string
	Errors, Failed []string
	Ms             int64
	Saved, Loaded  bool
	Tiles          []string
}

var faviconRe = regexp.MustCompile(`favicon`)

// shoot opens a board in a tab and takes its picture; clicks false leaves its controls alone (a gallery picture).
func shoot(cdp *cdpPipe, session, url string, view shotView, file string, clicks bool) shotResult {
	errs := &shotErrors{}
	var failMu sync.Mutex
	var failed []string
	started := time.Now()
	loaded := make(chan struct{})
	var once sync.Once
	urls := map[string]string{}
	stop := cdp.on(func(ev cdpEvent) {
		if ev.SessionID != session {
			return
		}
		p := ev.Params
		switch ev.Method {
		case "Page.loadEventFired":
			once.Do(func() { close(loaded) })
		case "Runtime.exceptionThrown":
			d, _ := p["exceptionDetails"].(map[string]any)
			msg := ""
			desc, hasDesc := "", false
			if ex, ok := d["exception"].(map[string]any); ok {
				desc, hasDesc = ex["description"].(string)
			}
			if hasDesc {
				msg, _, _ = strings.Cut(desc, "\n")
			} else if t, ok := d["text"]; ok && t != nil {
				msg = jscompat.String(t)
			}
			errs.push(line(msg))
		case "Runtime.consoleAPICalled":
			if p["type"] != "error" {
				return
			}
			args, ok := p["args"].([]any)
			if !ok {
				errs.push(line(""))
				return
			}
			parts := make([]string, len(args))
			for i, a := range args {
				m, _ := a.(map[string]any)
				v := m["value"]
				if v == nil {
					v = m["description"]
				}
				if v != nil {
					parts[i] = jscompat.String(v)
				}
			}
			errs.push(line(strings.Join(parts, " ")))
		case "Log.entryAdded":
			e, _ := p["entry"].(map[string]any)
			t, _ := e["text"].(string)
			if e["level"] == "error" && !strings.Contains(t, "Failed to load resource") {
				errs.push(line(jsStringOr(e["text"])))
			}
		case "Network.requestWillBeSent":
			req, _ := p["request"].(map[string]any)
			u := ""
			if v, ok := req["url"]; ok && v != nil {
				u = jscompat.String(v)
			}
			failMu.Lock()
			urls[jscompat.String(p["requestId"])] = u
			failMu.Unlock()
		case "Network.loadingFailed":
			if jscompat.Truthy(p["canceled"]) {
				return
			}
			failMu.Lock()
			pushLine(&failed, line(jsUndef(p, "errorText")+" "+urls[jscompat.String(p["requestId"])]))
			failMu.Unlock()
		case "Network.responseReceived":
			resp, _ := p["response"].(map[string]any)
			status, _ := resp["status"].(float64)
			u, _ := resp["url"].(string)
			if status >= 400 && !faviconRe.MatchString(u) {
				failMu.Lock()
				pushLine(&failed, line(jsUndef(resp, "status")+" "+jsUndef(resp, "url")))
				failMu.Unlock()
			}
		}
	})
	defer stop()
	result := func(status string, saved bool) shotResult {
		failMu.Lock()
		f := append([]string{}, failed...)
		failMu.Unlock()
		e := errs.list()
		if status == "" {
			status = shotStatus(e, f, false)
		}
		return shotResult{Status: status, Errors: e, Failed: f, Ms: time.Since(started).Milliseconds(), Saved: saved}
	}
	fail := func(err error) shotResult {
		errs.push(line(err.Error()))
		return result(statusError, false)
	}
	if _, err := cdp.send("Emulation.setDeviceMetricsOverride", map[string]any{"width": view.Width, "height": view.Height, "deviceScaleFactor": 1, "mobile": view.Mobile}, session); err != nil {
		return fail(err)
	}
	if clicks {
		if _, err := cdp.send("Emulation.setTouchEmulationEnabled", map[string]any{"enabled": view.Mobile}, session); err != nil {
			return fail(err)
		}
	}
	if _, err := cdp.send("Page.navigate", map[string]any{"url": url}, session); err != nil {
		return fail(err)
	}
	didLoad := false
	select {
	case <-loaded:
		didLoad = true
	case <-time.After(checkLoadTimeout):
	}
	time.Sleep(checkSettle)
	if _, err := cdp.send("Runtime.evaluate", map[string]any{"expression": dropBar}, session); err != nil {
		return fail(err)
	}
	// A heavy board under four busy tabs may still be drawing: blank only if it stays empty a few seconds more.
	blank := true
	for attempt := 0; attempt <= blankRetries && blank; attempt++ {
		if attempt > 0 {
			time.Sleep(blankRetryWait)
		}
		dom, err := cdp.send("DOM.getDocument", map[string]any{"depth": -1, "pierce": true}, session)
		if err != nil {
			return fail(err)
		}
		root, _ := dom["root"].(map[string]any)
		if root == nil {
			return fail(fmt.Errorf("Cannot read properties of undefined (reading 'nodeName')"))
		}
		text, media := pageContent(root)
		blank = text < 5 && media == 0
	}
	// Four tabs share one browser: a capture that misses its turn once gets another.
	capture := func() (map[string]any, error) {
		return cdp.send("Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 72}, session)
	}
	pic, err := capture()
	if err != nil {
		if pic, err = capture(); err != nil {
			return fail(err)
		}
	}
	data, _ := pic["data"].(string)
	if data != "" {
		raw, derr := base64.StdEncoding.DecodeString(data)
		if derr != nil {
			return fail(derr)
		}
		if err := os.WriteFile(file, raw, 0o666); err != nil {
			return fail(err)
		}
	}
	var tiles []string
	if clicks && !blank {
		tiles = shootTiles(cdp, session, view, file)
		clickThrough(cdp, session, view.Mobile, errs)
	}
	failMu.Lock()
	f := append([]string{}, failed...)
	failMu.Unlock()
	e := errs.list()
	return shotResult{Status: shotStatus(e, f, blank), Errors: e, Failed: f, Ms: time.Since(started).Milliseconds(), Saved: data != "", Loaded: didLoad, Tiles: tiles}
}

const (
	tileHeight = 1600
	maxTiles   = 4
)

// shootTiles takes the page below its first screen: a check that saw only the top missed most of a long page. The files
// are named after the board's picture; a page that cannot be measured has none.
func shootTiles(cdp *cdpPipe, session string, view shotView, file string) []string {
	m, err := cdp.send("Page.getLayoutMetrics", nil, session)
	if err != nil {
		return nil
	}
	size, _ := m["cssContentSize"].(map[string]any)
	height, _ := size["height"].(float64)
	var out []string
	for top := float64(view.Height); top < height-40 && len(out) < maxTiles; top += tileHeight {
		pic, err := cdp.send("Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 72, "captureBeyondViewport": true,
			"clip": map[string]any{"x": 0, "y": top, "width": view.Width, "height": min(tileHeight, height-top), "scale": 1}}, session)
		if err != nil {
			return out
		}
		data, _ := pic["data"].(string)
		raw, err := base64.StdEncoding.DecodeString(data)
		name := fmt.Sprintf("%s-%d.jpg", strings.TrimSuffix(file, ".jpg"), len(out)+2)
		if err != nil || len(raw) == 0 || os.WriteFile(name, raw, 0o666) != nil {
			return out
		}
		out = append(out, filepath.Base(name))
	}
	return out
}

func jsStringOr(v any) string {
	if v == nil {
		return ""
	}
	return jscompat.String(v)
}

// jsUndef is `${o.k}` where an absent key reads "undefined".
func jsUndef(o map[string]any, k string) string {
	v, ok := o[k]
	if !ok {
		return "undefined"
	}
	return jscompat.String(v)
}

// reportJSON is JSON.stringify(report, null, 2): the compact JavaScript bytes, indented (Indent leaves strings alone).
func reportJSON(r *CheckReport) []byte {
	var buf bytes.Buffer
	_ = json.Indent(&buf, nodejson.Marshal(r), "", "  ")
	return buf.Bytes()
}

// saveReport writes the report through a temporary file; the saves of one design queue, so the last one stays.
func (l *Library) saveReport(r *CheckReport) error {
	s := l.checks()
	s.mu.Lock()
	m := s.saves[r.Artifact]
	if m == nil {
		m = &sync.Mutex{}
		s.saves[r.Artifact] = m
	}
	snap := r.copy()
	s.mu.Unlock()
	m.Lock()
	defer m.Unlock()
	dir := l.CheckDir(snap.Artifact)
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return err
	}
	tmp := filepath.Join(dir, reportName+".tmp")
	if err := os.WriteFile(tmp, reportJSON(snap), 0o666); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, reportName))
}

func shotName(at int, view string) string { return fmt.Sprintf("%03d-%s.jpg", at+1, view) }

type checkTarget struct {
	board Board
	at    int
}

func strp(s string) *string { return &s }

// run checks the targets with four tabs of one browser; kept holds the last results of the boards not checked this
// time, by place in the design. A check of every board starts from an empty folder.
func (l *Library) runCheck(report *CheckReport, all []Board, targets []checkTarget, kept []*CheckBoard) {
	s := l.checks()
	defer func() {
		s.mu.Lock()
		delete(s.running, report.Artifact)
		s.mu.Unlock()
	}()
	finish := func() {
		s.mu.Lock()
		now := nowMs()
		report.FinishedAt = &now
		s.mu.Unlock()
		_ = l.saveReport(report)
	}
	dir := l.CheckDir(report.Artifact)
	if len(targets) == len(all) {
		_ = os.RemoveAll(dir)
	}
	_ = os.MkdirAll(dir, 0o777)
	bin := l.findChrome()
	if bin == "" {
		s.mu.Lock()
		report.Failure = strp(locale.Pick("Chrome is not installed on this machine: install google-chrome or set RUNTIME_DESIGN_CHROME", "На машине нет Chrome: поставьте google-chrome или задайте RUNTIME_DESIGN_CHROME"))
		s.mu.Unlock()
		finish()
		return
	}
	fatal := func(err error) {
		s.mu.Lock()
		report.Failure = strp(locale.Pick("The check was cut short: ", "Проверка оборвалась: ") + line(err.Error()))
		s.mu.Unlock()
	}
	var base string
	var err error
	if l.cfg.CheckPreview != nil {
		var port int
		if port, err = l.EnsureServer(); err == nil {
			var closeSlot func()
			base, closeSlot, err = l.cfg.CheckPreview(port)
			if err == nil {
				defer closeSlot()
			}
		}
	} else {
		base, err = libraryBase(l)
	}
	if err != nil {
		fatal(err)
		finish()
		return
	}
	b, err := l.launchBrowser(bin)
	if err != nil {
		fatal(err)
		finish()
		return
	}
	results := append([]*CheckBoard{}, kept...)
	slides := l.IsSlides(report.Artifact)
	var next int
	var nextMu sync.Mutex
	var firstErr error
	var wg sync.WaitGroup
	worker := func() error {
		t, err := b.cdp.send("Target.createTarget", map[string]any{"url": "about:blank"}, "")
		if err != nil {
			return err
		}
		a, err := b.cdp.send("Target.attachToTarget", map[string]any{"targetId": t["targetId"], "flatten": true}, "")
		if err != nil {
			return err
		}
		session, _ := a["sessionId"].(string)
		for _, d := range []string{"Page", "Runtime", "Log", "Network", "DOM"} {
			if _, err := b.cdp.send(d+".enable", nil, session); err != nil {
				return err
			}
		}
		for {
			nextMu.Lock()
			index := next
			next++
			nextMu.Unlock()
			if index >= len(targets) {
				return nil
			}
			tg := targets[index]
			var shots []CheckShot
			var reading *slideReading
			if slides {
				// A slide is read as it ends up, not halfway through its entrance.
				_, _ = b.cdp.send("Emulation.setEmulatedMedia", map[string]any{"features": []map[string]any{{"name": "prefers-reduced-motion", "value": "reduce"}}}, session)
			}
			for _, v := range l.checkViewsOf(report.Artifact, tg.board) {
				name := shotName(tg.at, v.ID)
				shot := shoot(b.cdp, session, base+BoardHref(report.Artifact, tg.board.Path), shotView{v.Width, v.Height, v.Mobile}, filepath.Join(dir, name), !slides)
				if slides && shot.Saved && shot.Status != statusBlank {
					reading = readSlide(b.cdp, session)
				}
				var ss *string
				if shot.Saved {
					ss = strp(name)
				}
				shots = append(shots, CheckShot{View: v.ID, Status: shot.Status, Screenshot: ss, Errors: shot.Errors, FailedRequests: shot.Failed, Ms: shot.Ms, Tiles: shot.Tiles})
				s.mu.Lock()
				report.Done++
				s.mu.Unlock()
			}
			statuses := make([]string, len(shots))
			for i, sh := range shots {
				statuses[i] = sh.Status
			}
			done := &CheckBoard{Title: tg.board.Title, Path: tg.board.Path, Shots: shots}
			if reading != nil {
				done.Findings, done.Facts = wordSlideFindings(reading.Findings), &reading.Facts
				if hasSlideError(done.Findings) {
					statuses = append(statuses, statusWarning)
				}
			}
			done.Status = worstStatus(statuses)
			s.mu.Lock()
			results[tg.at] = done
			// The report keeps the boards' own order while the tabs finish them out of order.
			report.Boards = report.Boards[:0:0]
			for _, r := range results {
				if r != nil {
					report.Boards = append(report.Boards, *r)
				}
			}
			if tg.at == 0 {
				report.Cover = shots[0].Screenshot
			}
			s.mu.Unlock()
			_ = l.saveReport(report)
		}
	}
	tabs := checkTabs
	if len(targets) < tabs {
		tabs = len(targets)
	}
	var errMu sync.Mutex
	for i := 0; i < tabs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := worker(); err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		fatal(firstErr)
	}
	b.close()
	if slides {
		l.checkDeckWhole(report, dir, results)
	}
	finish()
}

// checkDeckWhole compares the slides checked now and before, and draws the sheet of them all.
func (l *Library) checkDeckWhole(report *CheckReport, dir string, results []*CheckBoard) {
	var facts []factSlide
	var files []string
	for _, r := range results {
		if r == nil {
			continue
		}
		if r.Facts != nil {
			facts = append(facts, factSlide{r.Title, *r.Facts})
		}
		if len(r.Shots) > 0 && r.Shots[0].Screenshot != nil {
			files = append(files, *r.Shots[0].Screenshot)
		}
	}
	found, sheet := deckFindings(facts), writeDeckSheet(dir, files)
	s := l.checks()
	s.mu.Lock()
	defer s.mu.Unlock()
	report.Deck = found
	if sheet {
		report.Sheet = strp(sheetName)
	}
}

// parseReport reads a saved report leniently into its shape.
func parseReport(raw []byte) *CheckReport {
	var r CheckReport
	if json.Unmarshal(raw, &r) != nil {
		return nil
	}
	return &r
}

// ReadCheckReport is the running check of a design, else its last saved report: the value to answer with (the saved
// document as it is on disk), and its shape (nil when there is none).
func (l *Library) ReadCheckReport(ref string) (any, *CheckReport) {
	s := l.checks()
	s.mu.Lock()
	if live := s.running[ref]; live != nil {
		snap := live.copy()
		s.mu.Unlock()
		return snap, snap
	}
	s.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(l.CheckDir(ref), reportName))
	if err != nil {
		return nil, nil
	}
	doc, err := jsvalue.Parse([]byte(jscompat.DecodeUTF8(b)))
	if err != nil {
		return nil, nil
	}
	r := parseReport(b)
	if r == nil {
		r = &CheckReport{Artifact: ref}
	}
	return doc, r
}

// StartCheck starts a check of every board, or of those named (by path or title), and returns at once with the report
// as it fills; a check already running for the design is returned instead. Nil: no such design or board.
func (l *Library) StartCheck(ref string, only []string) *CheckReport {
	if !IsLibraryID(ref) {
		return nil
	}
	s := l.checks()
	s.mu.Lock()
	if live := s.running[ref]; live != nil {
		snap := live.copy()
		s.mu.Unlock()
		return snap
	}
	s.mu.Unlock()
	a := l.ReadArtifact(ref)
	if a == nil {
		return nil
	}
	named := func(b Board) bool {
		if len(only) == 0 {
			return true
		}
		for _, o := range only {
			if o == b.Path || o == b.Title || (b.ID != "" && o == b.ID) {
				return true
			}
		}
		return false
	}
	all := a.Boards
	var targets []checkTarget
	targeted := map[int]bool{}
	for at, b := range all {
		if named(b) {
			targets = append(targets, checkTarget{b, at})
			targeted[at] = true
		}
	}
	if len(targets) == 0 {
		return nil
	}
	// A check of some boards keeps the last results of the rest, while they are still at the place their files name.
	var previous *CheckReport
	if len(targets) < len(all) {
		_, previous = l.ReadCheckReport(ref)
	}
	kept := make([]*CheckBoard, len(all))
	for at, b := range all {
		if targeted[at] || previous == nil {
			continue
		}
		for i := range previous.Boards {
			last := &previous.Boards[i]
			if last.Path != b.Path {
				continue
			}
			ok := true
			for _, sh := range last.Shots {
				if sh.Screenshot != nil && *sh.Screenshot != shotName(at, sh.View) {
					ok = false
				}
			}
			if ok {
				c := *last
				kept[at] = &c
			}
			break
		}
	}
	total := 0
	for _, t := range targets {
		total += len(l.checkViewsOf(ref, t.board))
	}
	report := &CheckReport{Artifact: ref, StartedAt: nowMs(), Total: total, Boards: []CheckBoard{}}
	for _, k := range kept {
		if k != nil {
			report.Boards = append(report.Boards, *k)
		}
	}
	if len(kept) > 0 && kept[0] != nil && previous != nil {
		report.Cover = previous.Cover
	}
	s.mu.Lock()
	if live := s.running[ref]; live != nil {
		snap := live.copy()
		s.mu.Unlock()
		return snap
	}
	s.running[ref] = report
	snap := report.copy()
	s.mu.Unlock()
	go l.runCheck(report, all, targets, kept)
	return snap
}

var shotFileRe = regexp.MustCompile(`^\d{3}-(desktop|phone|slide)\.jpg$`)

// checkShotPath is a check's screenshot file, confined to the design's check folder; "" when the names are not one.
func (l *Library) checkShotPath(ref, file string) string {
	if !IsLibraryID(ref) || !shotFileRe.MatchString(file) {
		return ""
	}
	return filepath.Join(l.CheckDir(ref), file)
}

func checkSummary(r *CheckReport) *CheckSummary {
	s := &CheckSummary{FinishedAt: r.FinishedAt, Done: r.Done, Total: r.Total, Failure: r.Failure}
	for _, b := range r.Boards {
		switch b.Status {
		case statusError, statusBlank:
			s.Broken++
		case statusWarning:
			s.Warnings++
		}
	}
	return s
}

// checkShotURL is a screenshot's address for the panel, versioned by the check so a new one is never a cached one.
func (l *Library) checkShotURL(r *CheckReport, file string) string {
	return l.cfg.PlatformAPI + "/design/library/shot?artifact=" + EncodeURIComponent(r.Artifact) + "&file=" + EncodeURIComponent(file) +
		"&v=" + strconv.FormatInt(r.StartedAt, 10)
}

// CoverFile is the file of a design's cover (the first shot of its last check); "" when it was never checked.
func (l *Library) CoverFile(id string) string {
	_, r := l.ReadCheckReport(id)
	if r == nil || r.Cover == nil || *r.Cover == "" {
		return ""
	}
	return l.checkShotPath(id, *r.Cover)
}

// AttachChecks gives each design the cover and the outcome of its last check, if it was ever checked.
func (l *Library) AttachChecks(artifacts []*Artifact) {
	for _, a := range artifacts {
		_, r := l.ReadCheckReport(a.ID)
		if r == nil {
			continue
		}
		a.Cover = nil
		if r.Cover != nil && *r.Cover != "" {
			a.Cover = strp(l.checkShotURL(r, *r.Cover))
		}
		a.Check = checkSummary(r)
	}
}

// CheckSummaryOf is the outcome of the project's last check, nil when it was never checked: the machine puts it into
// the project's record, and the hub's library shows it with the machine off.
func (l *Library) CheckSummaryOf(id string) *CheckSummary {
	_, r := l.ReadCheckReport(id)
	if r == nil {
		return nil
	}
	return checkSummary(r)
}

// AgentShot is a shot as an agent reads it: the screenshot as a file it can open.
type AgentShot = CheckShot

type AgentBoard struct {
	Title  string      `json:"title"`
	Path   string      `json:"path"`
	Status string      `json:"status"`
	Shots  []AgentShot `json:"shots"`
	// Findings are the defects of a deck's slide.
	Findings []SlideFinding `json:"findings,omitempty"`
}

// AgentReport is what /api/cli/design answers about a check.
type AgentReport struct {
	Artifact string       `json:"artifact"`
	Finished bool         `json:"finished"`
	Failure  *string      `json:"failure"`
	Boards   []AgentBoard `json:"boards"`
	// Sources are the findings about pages written as modules (pages/<name>.tsx): a board that is not current.
	Sources []PageSourceProblem `json:"sources"`
	// Deck is what is wrong with a deck's slides taken together, Sheet the picture of all of them.
	Deck  []SlideFinding `json:"deck,omitempty"`
	Sheet *string        `json:"sheet,omitempty"`
}

// ForAgent is a report as an agent reads it: every board and view with its status, problems and screenshot file.
func (l *Library) ForAgent(r *CheckReport) AgentReport {
	dir := l.CheckDir(r.Artifact)
	out := AgentReport{Artifact: r.Artifact, Finished: r.FinishedAt != nil, Failure: r.Failure, Boards: []AgentBoard{}, Sources: []PageSourceProblem{}, Deck: r.Deck}
	if r.Sheet != nil {
		out.Sheet = strp(filepath.Join(dir, *r.Sheet))
	}
	if p := l.PageSourceProblems(r.Artifact); p != nil {
		out.Sources = p
	}
	for _, b := range r.Boards {
		ab := AgentBoard{Title: b.Title, Path: b.Path, Status: b.Status, Shots: []AgentShot{}, Findings: b.Findings}
		for _, sh := range b.Shots {
			if sh.Screenshot != nil {
				sh.Screenshot = strp(filepath.Join(dir, *sh.Screenshot))
			}
			tiles := make([]string, len(sh.Tiles))
			for i, t := range sh.Tiles {
				tiles[i] = filepath.Join(dir, t)
			}
			sh.Tiles = tiles
			ab.Shots = append(ab.Shots, sh)
		}
		out.Boards = append(out.Boards, ab)
	}
	return out
}
