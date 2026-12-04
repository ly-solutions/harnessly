package design

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"
)

// Probe opens url in a page width×height and waits until expr (a JavaScript expression) gives a string that is not
// empty; it returns that string and the page's picture (JPEG), cut to the element clip (a CSS selector) when given. The widget check
// draws a widget with the interface's own renderer and lets the page measure itself.
func (s *Shooter) Probe(ctx context.Context, url string, width, height int, expr, clip string, wait time.Duration) (string, []byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.br != nil {
		select {
		case <-s.br.exited:
			s.br = nil
		default:
		}
	}
	if s.br == nil {
		br, err := s.l.launchBrowser(s.bin)
		if err != nil {
			return "", nil, err
		}
		s.br = br
	}
	br := s.br
	t, err := br.cdp.send("Target.createTarget", map[string]any{"url": "about:blank"}, "")
	if err != nil {
		s.drop()
		return "", nil, err
	}
	targetID := t["targetId"]
	defer func() { _, _ = br.cdp.send("Target.closeTarget", map[string]any{"targetId": targetID}, "") }()
	a, err := br.cdp.send("Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, "")
	if err != nil {
		return "", nil, err
	}
	session, _ := a["sessionId"].(string)
	for _, d := range []string{"Page", "Runtime"} {
		if _, err := br.cdp.send(d+".enable", nil, session); err != nil {
			return "", nil, err
		}
	}
	if _, err := br.cdp.send("Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": height, "deviceScaleFactor": 2, "mobile": false}, session); err != nil {
		return "", nil, err
	}
	if _, err := br.cdp.send("Page.navigate", map[string]any{"url": url}, session); err != nil {
		return "", nil, err
	}
	deadline := time.Now().Add(wait)
	value := ""
	for value == "" {
		if time.Now().After(deadline) {
			s.drop()
			return "", nil, errors.New("design: the page gave no answer in time")
		}
		select {
		case <-ctx.Done():
			s.drop()
			return "", nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
		r, err := br.cdp.send("Runtime.evaluate", map[string]any{"expression": expr, "returnByValue": true}, session)
		if err != nil {
			return "", nil, err
		}
		value = evalString(r)
	}
	shot := map[string]any{"format": "jpeg", "quality": 80, "captureBeyondViewport": true}
	if clip != "" {
		r, err := br.cdp.send("Runtime.evaluate", map[string]any{"returnByValue": true, "expression": `(() => { const e = document.querySelector(` +
			strconv.Quote(clip) + `); if (!e) return ''; const r = e.getBoundingClientRect(); return JSON.stringify({x: r.x, y: r.y, width: r.width, height: Math.max(r.height, e.scrollHeight), scale: 1}); })()`}, session)
		var box map[string]any
		if err == nil && json.Unmarshal([]byte(evalString(r)), &box) == nil {
			shot["clip"] = box
		}
	}
	pic, err := br.cdp.send("Page.captureScreenshot", shot, session)
	if err != nil {
		return value, nil, nil
	}
	data, _ := pic["data"].(string)
	img, _ := base64.StdEncoding.DecodeString(data)
	return value, img, nil
}
