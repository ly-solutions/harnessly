package main

import (
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/push"
)

// inboxNoticeRoutes: Inbox's urgent item, passed on by the hub with the scoped triage grant, is pushed to
// every device the person subscribed here, seen or not: an urgent notice is for wherever the person is. No link and no
// tab: a tap opens the app.
func inboxNoticeRoutes(d deps, sender func() *push.Sender) []gate.Route {
	h := func(w http.ResponseWriter, r *http.Request) {
		claims := d.Claims(r)
		if claims["aud"] != hubproto.InboxTriageAudience || claims["sub"] == "" || claims["sub"] == nil {
			secretJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method-not-allowed"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hubproto.InboxNoticeMaxBody))
		var b hubproto.InboxNoticeInput
		if err != nil || json.Unmarshal(raw, &b) != nil || !b.Valid() {
			secretJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid-request"})
			return
		}
		s := sender()
		if s == nil {
			secretJSON(w, http.StatusOK, map[string]int{"sent": 0})
			return
		}
		title, body := push.Clip(b.Title, 90), push.Clip(b.Text, 180)
		at := time.Now().UnixMilli()
		msg := push.Message{Kind: "inbox", Title: title, Body: body, ConversationTitle: title, Detail: body,
			Tag: s.TagPrefix() + "inbox-" + time.UnixMilli(at).Format("150405.000"), At: at}
		sent := 0
		for _, sub := range s.Store.Subscriptions() {
			st, _ := s.Send(sub, msg)
			switch {
			case st == http.StatusGone || st == http.StatusNotFound:
				_ = s.Store.Remove(sub.Endpoint)
			case st >= 200 && st < 300:
				sent++
			}
		}
		secretJSON(w, http.StatusOK, map[string]int{"sent": sent})
	}
	return []gate.Route{{Match: func(r *http.Request) bool { return r.URL.Path == platformAPI+hubproto.InboxNoticeSuffix }, Handler: http.HandlerFunc(h)}}
}

// inboxPusher is the machine's push sender, or nil where push is not configured.
func inboxPusher(d deps) func() *push.Sender {
	return func() *push.Sender {
		h := hookConfigFromEnv(d.ConfigFile)
		if h.PushSubject == "" || h.PushTagPrefix == "" {
			return nil
		}
		return newSharedPusher(d.DataDir, h)
	}
}
