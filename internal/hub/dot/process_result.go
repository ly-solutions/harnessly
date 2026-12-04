package dot

import (
	"net/url"
	"strings"
)

const processResultPrompt = `Для текущего рендера, выката, CI или другого процесса с известным ходом используй kind=process, title, ссылку на процесс в url и process: {stages:[{label,progress,weight}],now,etaAt,startedAt,preview:{kind,url,label,lines},meta:[{kind,text}]}. progress — 0–100, weight — относительная ширина этапа. Метаданные kind: machine, cost, time, commits. preview.kind — frame с HTTPS URL кадра, log с последними строками или none, если источник не даёт превью. Бери этапы, прогресс, etaAt (ожидаемое окончание) и startedAt (фактический старт) из источника, время — Unix мс. Не записывай обратный отсчёт текстом. Неизвестное пропускай. Для самостоятельного текста передавай summary с абзацами и Markdown-списком, без пустого result.`

type ProcessStage struct {
	Label    string  `json:"label"`
	Progress float64 `json:"progress"`
	Weight   float64 `json:"weight"`
}

type ProcessPreview struct {
	Kind  string   `json:"kind"`
	URL   string   `json:"url,omitempty"`
	Label string   `json:"label,omitempty"`
	Lines []string `json:"lines,omitempty"`
}

type ProcessMeta struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

type ProcessResult struct {
	ETAAt     int64           `json:"etaAt,omitempty"`
	StartedAt int64           `json:"startedAt,omitempty"`
	Stages    []ProcessStage  `json:"stages,omitempty"`
	Now       string          `json:"now,omitempty"`
	ETA       string          `json:"eta,omitempty"`
	Preview   *ProcessPreview `json:"preview,omitempty"`
	Meta      []ProcessMeta   `json:"meta,omitempty"`
}

func cleanProcess(in *ProcessResult) *ProcessResult {
	if in == nil {
		return nil
	}
	out := &ProcessResult{ETAAt: cardTime(in.ETAAt), StartedAt: cardTime(in.StartedAt), Now: clip(strings.TrimSpace(in.Now), 200), ETA: clip(strings.TrimSpace(in.ETA), 80)}
	for _, stage := range in.Stages[:min(12, len(in.Stages))] {
		stage.Label = clip(strings.TrimSpace(stage.Label), 80)
		if stage.Label == "" {
			continue
		}
		stage.Progress = max(0, min(stage.Progress, 100))
		if stage.Weight <= 0 {
			stage.Weight = 1
		}
		stage.Weight = min(stage.Weight, 100)
		out.Stages = append(out.Stages, stage)
	}
	for _, meta := range in.Meta[:min(8, len(in.Meta))] {
		switch meta.Kind {
		case "machine", "cost", "time", "commits":
			if text := clip(strings.TrimSpace(meta.Text), 100); text != "" {
				out.Meta = append(out.Meta, ProcessMeta{Kind: meta.Kind, Text: text})
			}
		}
	}
	if preview := in.Preview; preview != nil {
		switch preview.Kind {
		case "frame":
			if u, err := url.Parse(preview.URL); err == nil && len(preview.URL) <= 2000 &&
				u.Scheme == "https" && u.Host != "" && u.User == nil {
				out.Preview = &ProcessPreview{Kind: "frame", URL: u.String(), Label: clip(preview.Label, 120)}
			}
		case "log":
			for _, line := range preview.Lines[max(0, len(preview.Lines)-8):] {
				if line = clip(strings.TrimSpace(line), 360); line != "" {
					if out.Preview == nil {
						out.Preview = &ProcessPreview{Kind: "log"}
					}
					out.Preview.Lines = append(out.Preview.Lines, line)
				}
			}
		}
	}
	return out
}
