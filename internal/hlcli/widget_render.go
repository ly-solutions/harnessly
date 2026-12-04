package hlcli

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// The render check of harnessly widget check --render: the widget is drawn by the interface's own renderer
// (the page ?dev=widgetrender of this machine's runtime) in a headless browser, in both themes and at the narrowest
// and a wide card, and the page measures it: W301 something sticks out, W302 too tall, W303 text too faint, W304 the
// page failed, W305 nothing drawn. The pictures are kept for the agent to look at.

var renderWidths = []int{320, 560}

type renderReport struct {
	Height   int `json:"height"`
	Findings []struct {
		Code    string `json:"code"`
		Path    string `json:"path"`
		Message string `json:"message"`
	} `json:"findings"`
}

// renderWidget draws the tree (expanded, valid) at page — the runtime's address or another page that serves the
// interface — and gives the findings and the paths of the pictures written into dir.
func renderWidget(ctx context.Context, page string, tree map[string]any, dir string) ([]widgetcatalog.Error, []string, error) {
	raw, err := json.Marshal(widgetcatalog.Expand(tree))
	if err != nil {
		return nil, nil, err
	}
	if dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	sh, err := design.NewShooter("")
	if err != nil {
		return nil, nil, fmt.Errorf("no browser on this machine to draw the widget with: %w", err)
	}
	defer sh.Close()
	hash := base64.RawURLEncoding.EncodeToString(raw)
	var findings []widgetcatalog.Error
	var shots []string
	seen := map[string]bool{}
	for _, theme := range []string{"light", "dark"} {
		for _, w := range renderWidths {
			url := fmt.Sprintf("%s/?dev=widgetrender&w=%d&theme=%s#%s", page, w, theme, hash)
			value, shot, err := sh.Probe(ctx, url, w+32, 900, "window.__widgetReport || ''", "[data-testid=widget]", 20*time.Second)
			if err != nil {
				return nil, nil, fmt.Errorf("the widget page did not draw (%s): %w", url[:min(len(url), 80)], err)
			}
			var rep renderReport
			if err := json.Unmarshal([]byte(value), &rep); err != nil {
				return nil, nil, fmt.Errorf("the widget page answered no report: %w", err)
			}
			for _, f := range rep.Findings {
				key := f.Code + f.Path + theme
				if f.Code != "W303" {
					key = f.Code + f.Path
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				findings = append(findings, widgetcatalog.Error{Code: f.Code, Path: fmt.Sprintf("%s@%s %dpx", f.Path, theme, w), Msg: f.Message})
			}
			if len(shot) > 0 && dir != "" {
				file := filepath.Join(dir, fmt.Sprintf("widget-%s-%d.jpg", theme, w))
				if os.WriteFile(file, shot, 0o644) == nil {
					shots = append(shots, file)
				}
			}
		}
	}
	return findings, shots, nil
}
