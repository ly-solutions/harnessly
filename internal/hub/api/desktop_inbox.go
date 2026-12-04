package api

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hub/noticehub"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Only notices already addressed to this person are candidates for the notch.
func desktopInbox(ctx context.Context, hub *noticehub.Service, owner string) []hubproto.DesktopInboxItem {
	if owner == "" || hub.Notices == nil {
		return nil
	}
	rows, err := hub.Notices.Store.Items(ctx, owner, 40)
	if err != nil {
		return nil
	}
	var out []hubproto.DesktopInboxItem
	for _, row := range rows {
		kind := desktopInboxKind(row.Key)
		if kind == "" {
			continue
		}
		var payload struct {
			Title string `json:"title"`
			Text  string `json:"text"`
			Link  string `json:"link"`
		}
		if json.Unmarshal(row.Doc, &payload) != nil || strings.TrimSpace(payload.Title) == "" {
			continue
		}
		item := hubproto.DesktopInboxItem{
			ID: row.Key, Kind: kind, Title: desktopInboxText(payload.Title, 160),
			Text: desktopInboxText(payload.Text, 400), At: row.At,
		}
		if len(payload.Link) <= 1024 {
			if link, err := url.Parse(payload.Link); err == nil && link.Scheme == "https" && link.Hostname() != "" && link.User == nil {
				item.URL = link.String()
			}
		}
		out = append(out, item)
		if len(out) == 12 {
			break
		}
	}
	return out
}

func desktopInboxKind(key string) string {
	switch {
	case strings.HasPrefix(key, "mention:"):
		return "comment"
	case strings.HasPrefix(key, "access-request:"):
		return "access_request"
	case strings.HasPrefix(key, "access-decision:"):
		return "access_decision"
	case strings.HasPrefix(key, "inbox:"):
		return "urgent"
	}
	return ""
}

func desktopInboxText(value string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	return string(runes[:min(len(runes), limit)])
}
