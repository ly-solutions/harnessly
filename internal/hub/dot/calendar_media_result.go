package dot

import (
	"net/url"
	"sort"
	"strings"
)

type MeetingParticipant struct {
	Name      string `json:"name"`
	AvatarURL string `json:"avatarUrl,omitempty"`
	Confirmed bool   `json:"confirmed,omitempty"`
}

type MeetingArtifact struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Details string `json:"details,omitempty"`
	URL     string `json:"url"`
}

type MeetingResult struct {
	Subject      string               `json:"subject,omitempty"`
	Artifacts    []MeetingArtifact    `json:"artifacts,omitempty"`
	StartsAt     int64                `json:"startsAt"`
	EndsAt       int64                `json:"endsAt,omitempty"`
	Location     string               `json:"location,omitempty"`
	LocationURL  string               `json:"locationUrl,omitempty"`
	JoinURL      string               `json:"joinUrl,omitempty"`
	Status       string               `json:"status,omitempty"`
	Participants []MeetingParticipant `json:"participants,omitempty"`
	Prep         []string             `json:"prep,omitempty"`
}

type AgendaEntry struct {
	StartsAt int64  `json:"startsAt"`
	EndsAt   int64  `json:"endsAt,omitempty"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	Tone     string `json:"tone,omitempty"`
}

type ResultFile struct {
	Name    string `json:"name"`
	URL     string `json:"url"`
	Type    string `json:"type,omitempty"`
	Size    string `json:"size,omitempty"`
	Details string `json:"details,omitempty"`
}

type ResultMedia struct {
	Kind       string `json:"kind"`
	URL        string `json:"url"`
	PreviewURL string `json:"previewUrl,omitempty"`
	Title      string `json:"title,omitempty"`
}

func cardURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2000 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return ""
	}
	return raw
}

func cardText(value string) string {
	return clip(strings.TrimSpace(value), 280)
}

func cardTime(value int64) int64 {
	if value <= 0 || value > 253402300799999 {
		return 0
	}
	return value
}

func cleanCalendarMedia(r, in *Result) {
	r.Meeting, r.Agenda, r.Files, r.Media = nil, nil, nil, nil
	switch r.Kind {
	case "meeting":
		if in.Meeting == nil || cardTime(in.Meeting.StartsAt) == 0 {
			return
		}
		m := *in.Meeting
		m.EndsAt = cardTime(m.EndsAt)
		if m.EndsAt <= m.StartsAt {
			m.EndsAt = 0
		}
		m.Subject = clip(cardText(m.Subject), 120)
		m.Location, m.Status = cardText(m.Location), cardText(m.Status)
		m.LocationURL, m.JoinURL = cardURL(m.LocationURL), cardURL(m.JoinURL)
		m.Participants, m.Prep, m.Artifacts = nil, nil, nil
		for _, p := range in.Meeting.Participants[:min(len(in.Meeting.Participants), 24)] {
			p.Name, p.AvatarURL = cardText(p.Name), cardURL(p.AvatarURL)
			if p.Name != "" {
				m.Participants = append(m.Participants, p)
			}
		}
		for _, point := range in.Meeting.Prep {
			if point = cardText(point); point != "" {
				m.Prep = append(m.Prep, point)
			}
			if len(m.Prep) == 3 {
				break
			}
		}
		for _, artifact := range in.Meeting.Artifacts[:min(len(in.Meeting.Artifacts), 8)] {
			switch artifact.Kind {
			case "doc", "board", "draft":
				artifact.Title, artifact.Details, artifact.URL = cardText(artifact.Title), cardText(artifact.Details), cardURL(artifact.URL)
				if artifact.Title != "" && artifact.URL != "" {
					m.Artifacts = append(m.Artifacts, artifact)
				}
			}
		}
		r.Meeting = &m
	case "agenda":
		for _, row := range in.Agenda[:min(len(in.Agenda), 40)] {
			row.Title, row.Subtitle = cardText(row.Title), cardText(row.Subtitle)
			if row.Title == "" || cardTime(row.StartsAt) == 0 {
				continue
			}
			row.EndsAt = cardTime(row.EndsAt)
			if row.EndsAt <= row.StartsAt {
				row.EndsAt = 0
			}
			switch row.Tone {
			case "focus", "deadline", "meeting":
			default:
				row.Tone = ""
			}
			r.Agenda = append(r.Agenda, row)
		}
		sort.SliceStable(r.Agenda, func(i, j int) bool { return r.Agenda[i].StartsAt < r.Agenda[j].StartsAt })
	case "files":
		for _, f := range in.Files[:min(len(in.Files), 24)] {
			f.Name, f.URL = cardText(f.Name), cardURL(f.URL)
			f.Type, f.Size, f.Details = clip(cardText(f.Type), 8), cardText(f.Size), cardText(f.Details)
			if f.Name != "" && f.URL != "" {
				r.Files = append(r.Files, f)
			}
		}
	case "media":
		for _, media := range in.Media[:min(len(in.Media), 24)] {
			media.URL, media.PreviewURL, media.Title = cardURL(media.URL), cardURL(media.PreviewURL), cardText(media.Title)
			if media.URL != "" && (media.Kind == "image" || media.Kind == "video") {
				r.Media = append(r.Media, media)
			}
		}
	}
}

const calendarMediaResultPrompt = "Для встречи используй kind=meeting, title и meeting: startsAt, endsAt (Unix мс), subject (с кем созвон, имя в творительном падеже), location, locationUrl (ссылка места), joinUrl (ссылка подключения), status, participants [{name,avatarUrl,confirmed}], prep (до трёх конкретных пунктов из переписки или задач), artifacts [{kind,title,details,url}] (kind — doc, board или draft, только уже подготовленные артефакты). Заголовок с фазой встречи строит интерфейс, summary оставь для контекста. Для других событий передавай относительное время полем relativeAt (Unix мс) в result, для текста без карточки kind=text. Не записывай «через N» или «N минут назад» строкой. Для планов дня используй kind=agenda и agenda [{startsAt,endsAt,title,subtitle,tone}], tone: meeting, focus или deadline. Для вложений используй kind=files и files [{name,url,type,size,details}], type — расширение. Для фото и клипов используй kind=media и media [{kind,url,previewUrl,title}], kind — image или video. Передавай только реальные данные источника и прямые HTTPS-ссылки, пропускай неизвестные поля."
