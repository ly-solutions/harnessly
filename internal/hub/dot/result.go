package dot

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

var telegramThreadRE = regexp.MustCompile(`^-?[0-9]{1,20}$`)
var resultWidgetID = regexp.MustCompile(`^dot-[0-9a-f]{16}$`)

// Result carries display data for one typed card in the Dot feed.
type ResultTopic struct {
	Title string   `json:"title"`
	Lines []string `json:"lines"`
}

type DocumentPoint struct {
	Title   string `json:"title"`
	Meaning string `json:"meaning"`
}

const documentResultPrompt = "Для любого документа, включая документ дайджеста, используй --result с kind=doc, title, HTTPS url, period, тремя points (объекты title и meaning: что это значит для нас), storyCount и readingMinutes. Указывай только известные период и количество, readingMinutes оцени по объёму документа."

type WatchResultRow struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	What string `json:"what"`
}

type WatchQuestion struct {
	Name       string           `json:"name"`
	Question   string           `json:"question"`
	Options    []string         `json:"options"`
	Connection string           `json:"connection,omitempty"`
	Version    int64            `json:"version,omitempty"`
	Selections []WatchSelection `json:"selections,omitempty"`
	// Kind "request" is the card's one free-text block: what the person types goes to Metis, not into a connection.
	Kind string `json:"kind,omitempty"`
}

type WatchSelection struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Custom   bool   `json:"custom,omitempty"`
	Enabled  bool   `json:"enabled"`
	Removed  bool   `json:"removed,omitempty"`
	RunID    string `json:"runId,omitempty"`
	SourceID string `json:"sourceId,omitempty"`
	Error    string `json:"error,omitempty"`
	// Request is the person's message that carried this custom item to Metis; Note is where its answer is.
	Request string `json:"request,omitempty"`
	Note    string `json:"note,omitempty"`
}

type MetricPoint struct {
	At    int64    `json:"at"`
	Value *float64 `json:"value"`
}

type MetricRange struct {
	Min   *float64 `json:"min"`
	Max   *float64 `json:"max"`
	Label string   `json:"label,omitempty"`
}

type MetricThreshold struct {
	Value *float64 `json:"value"`
	Label string   `json:"label,omitempty"`
}

type MetricDeployment struct {
	At    int64  `json:"at"`
	Label string `json:"label"`
}

type MetricResult struct {
	Series     []MetricPoint     `json:"series,omitempty"`
	Unit       string            `json:"unit,omitempty"`
	Normal     *MetricRange      `json:"normal,omitempty"`
	Threshold  *MetricThreshold  `json:"threshold,omitempty"`
	Deployment *MetricDeployment `json:"deployment,omitempty"`
	Delta      string            `json:"delta,omitempty"`
	Impact     string            `json:"impact,omitempty"`
}

type Result struct {
	Sections   []DigestSection  `json:"sections,omitempty"`
	RelativeAt int64            `json:"relativeAt,omitempty"`
	Meeting    *MeetingResult   `json:"meeting,omitempty"`
	Agenda     []AgendaEntry    `json:"agenda,omitempty"`
	Files      []ResultFile     `json:"files,omitempty"`
	Media      []ResultMedia    `json:"media,omitempty"`
	Process    *ProcessResult   `json:"process,omitempty"`
	Metric     *MetricResult    `json:"metric,omitempty"`
	Added      []WatchResultRow `json:"added,omitempty"`
	Offer      []WatchResultRow `json:"offer,omitempty"`
	Ask        []WatchQuestion  `json:"ask,omitempty"`
	Topics     []ResultTopic    `json:"topics,omitempty"`
	Kind       string           `json:"kind"`
	// Tree is the widget of primitives: kind "tree" is drawn from it alone, a catalog block carries
	// its expanded preset next to the flat fields of the old renderer.
	Tree           json.RawMessage `json:"tree,omitempty"`
	Tone           string          `json:"tone,omitempty"`
	Title          string          `json:"title,omitempty"`
	Subtitle       string          `json:"subtitle,omitempty"`
	Text           string          `json:"text,omitempty"`
	URL            string          `json:"url,omitempty"`
	From           string          `json:"from,omitempty"`
	To             string          `json:"to,omitempty"`
	Departure      string          `json:"departure,omitempty"`
	Arrival        string          `json:"arrival,omitempty"`
	Duration       string          `json:"duration,omitempty"`
	Value          string          `json:"value,omitempty"`
	Status         string          `json:"status,omitempty"`
	Stages         []string        `json:"stages,omitempty"`
	Stage          int             `json:"stage,omitempty"`
	Points         []float64       `json:"-"`
	DocPoints      []DocumentPoint `json:"-"`
	Period         string          `json:"period,omitempty"`
	StoryCount     int             `json:"storyCount,omitempty"`
	ReadingMinutes int             `json:"readingMinutes,omitempty"`
	Recipient      string          `json:"recipient,omitempty"`
	ChatID         string          `json:"chatId,omitempty"`
	Choices        []string        `json:"choices,omitempty"`
	WidgetID       string          `json:"widgetId,omitempty"`
}

// Document previews and sparklines use different types for the same wire field.
func (r Result) MarshalJSON() ([]byte, error) {
	type fields Result
	var points any
	if r.Kind == "doc" && len(r.DocPoints) > 0 {
		points = r.DocPoints
	} else if r.Kind != "doc" && len(r.Points) > 0 {
		points = r.Points
	}
	return json.Marshal(struct {
		fields
		Points any `json:"points,omitempty"`
	}{fields(r), points})
}

func (r *Result) UnmarshalJSON(data []byte) error {
	type fields Result
	var decoded struct {
		fields
		Points json.RawMessage `json:"points"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = Result(decoded.fields)
	if len(decoded.Points) == 0 {
		return nil
	}
	if r.Kind == "doc" {
		return json.Unmarshal(decoded.Points, &r.DocPoints)
	}
	return json.Unmarshal(decoded.Points, &r.Points)
}

func cleanResult(in *Result) *Result {
	if in == nil {
		return nil
	}
	r := *in
	if len(r.Tree) > 0 {
		if _, errs := widgetcatalog.CheckTreeRaw(r.Tree); len(errs) > 0 {
			r.Tree = nil
		}
	}
	if r.Kind == "tree" && len(r.Tree) == 0 {
		return nil
	}
	switch r.Kind {
	case "ticket", "deal", "issue", "mr", "metric", "alert", "doc", "message", "choice", "widget", "digest", "watch", "process", "meeting", "agenda", "files", "media", "text", "file", "image", "tree", "daily_digest":
	default:
		return nil
	}
	if r.Kind == "widget" && !resultWidgetID.MatchString(r.WidgetID) {
		return nil
	}
	for _, field := range []*string{&r.Title, &r.Subtitle, &r.From, &r.To, &r.Departure, &r.Arrival, &r.Duration, &r.Value, &r.Status, &r.Recipient, &r.ChatID, &r.WidgetID} {
		*field = clip(strings.TrimSpace(*field), 240)
	}
	r.Text = clip(strings.TrimSpace(r.Text), 4000)
	if !slices.Contains([]string{"", "neutral", "ok", "warn", "danger", "info"}, r.Tone) {
		r.Tone = ""
	}
	if u, err := url.Parse(r.URL); err != nil || len(r.URL) > 2000 || u.Scheme != "https" || u.Host == "" || u.User != nil {
		r.URL = ""
	}
	cleanList := func(values []string, limit int) []string {
		out := make([]string, 0, min(len(values), limit))
		for _, v := range values[:min(len(values), limit)] {
			if v = clip(strings.TrimSpace(v), 180); v != "" {
				out = append(out, v)
			}
		}
		return out
	}
	r.Stages = cleanList(r.Stages, 8)
	r.Choices = cleanList(r.Choices, 4)
	r.Topics = nil
	if r.Kind == "digest" {
		for _, topic := range in.Topics[:min(len(in.Topics), 8)] {
			title := clip(strings.TrimSpace(topic.Title), 100)
			lines := cleanList(topic.Lines, 8)
			if title != "" && len(lines) > 0 {
				r.Topics = append(r.Topics, ResultTopic{Title: title, Lines: lines})
			}
		}
	}
	r.DocPoints = nil
	if r.Kind == "doc" {
		r.Period = clip(strings.TrimSpace(r.Period), 100)
		r.StoryCount = max(0, r.StoryCount)
		r.ReadingMinutes = max(0, r.ReadingMinutes)
		for _, point := range in.DocPoints {
			title := clip(strings.TrimSpace(point.Title), 150)
			meaning := clip(strings.TrimSpace(point.Meaning), 280)
			if title != "" && meaning != "" {
				r.DocPoints = append(r.DocPoints, DocumentPoint{Title: title, Meaning: meaning})
			}
			if len(r.DocPoints) == 3 {
				break
			}
		}
	}
	r.RelativeAt = cardTime(r.RelativeAt)
	cleanCalendarMedia(&r, in)
	r.Process = nil
	if r.Kind == "process" {
		r.Process = cleanProcess(in.Process)
	}
	r.Metric = nil
	if r.Kind == "metric" || r.Kind == "alert" {
		r.Metric = cleanMetric(in.Metric)
	}
	r.Points = r.Points[:min(len(r.Points), 64)]
	r.Stage = max(0, min(r.Stage, len(r.Stages)-1))
	if r.Kind != "daily_digest" {
		r.Sections = nil
	} else if len(in.Sections) > 0 {
		sections := make([]DigestSection, len(in.Sections))
		for i, sec := range in.Sections {
			points := make([]DigestPoint, len(sec.Points))
			for j, pt := range sec.Points {
				if pt.Draft != nil {
					d := *pt.Draft
					d.Recipient = clip(strings.TrimSpace(d.Recipient), 120)
					d.Text = clip(strings.TrimSpace(d.Text), maxDraftText)
					d.ChatID = clip(strings.TrimSpace(d.ChatID), 64)
					d.ActionID = clip(strings.TrimSpace(d.ActionID), 64)
					pt.Draft = &d
				}
				points[j] = pt
			}
			sec.Points = points
			sections[i] = sec
		}
		r.Sections = sections
	}
	if len(r.Tree) == 0 {
		r.Tree = legacyTree(&r)
	}
	return &r
}

func decodeResult(raw string) *Result {
	var result Result
	if raw == "" || json.Unmarshal([]byte(raw), &result) != nil {
		return nil
	}
	return cleanResult(&result)
}

func applyResultActions(rep *WorkerReport) {
	if rep.Result == nil {
		return
	}
	if rep.Result.Kind == "daily_digest" {
		applyDigestActions(rep)
		return
	}
	if rep.Result.Kind != "message" || rep.Result.Text == "" {
		return
	}
	if rep.Attachment == nil {
		rep.Attachment = &Attachment{Kind: "draft", Title: rep.Result.Recipient, Preview: rep.Result.Text}
		if telegramThreadRE.MatchString(rep.Result.ChatID) {
			rep.Attachment.Meta = map[string]string{"telegramChat": rep.Result.ChatID}
			rep.Actions = append(rep.Actions, ActionButton{ID: "send_tg", Kind: "send_tg", Label: "Отправить", Primary: true, DoneText: "Отправлено"})
		}
	}
	editable := false
	for _, action := range rep.Actions {
		editable = editable || action.Kind == "edit"
	}
	if !editable {
		rep.Actions = append(rep.Actions, ActionButton{ID: "edit_draft", Kind: "edit", Label: "Изменить"})
	}
}
