package proxy

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const inboxNoticePath = "/api/platform" + hubproto.InboxNoticeSuffix

// InboxNoticesPerHour bounds what Inbox may ring one person with; a burst beyond it is refused, not queued.
const InboxNoticesPerHour = 20

// Bell rings a hub notice in a person's bell (noticehub.RingAs); it reports whether a new notice was put.
type Bell func(ctx context.Context, userID, email, key, title, text, link string) bool

// UseBell gives the proxy the person's bell for Inbox notices; without it the bell part is skipped.
func (s *Service) UseBell(b Bell) { s.bell = b }

type noticeBook struct {
	mu   sync.Mutex
	sent map[string][]time.Time
}

// take reports whether the person still has room in the hour, and counts the notice if so.
func (b *noticeBook) take(person string, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent == nil {
		b.sent = map[string][]time.Time{}
	}
	keep := b.sent[person][:0]
	for _, t := range b.sent[person] {
		if now.Sub(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	if len(keep) >= InboxNoticesPerHour {
		b.sent[person] = keep
		return false
	}
	b.sent[person] = append(keep, now)
	return true
}

// inboxNotice: Inbox, with its own triage credential, tells one person of something urgent. Only that person is
// reached: the bell of their hub account and the devices subscribed on their own machine (the inbox-triage switch,
// as for triage). A link must be https; the push carries no link.
func (s *Service) inboxNotice(w http.ResponseWriter, r *http.Request) error {
	key := s.cfg.InboxTriageToken
	if len(key) < 32 || key == s.cfg.LaunchToken {
		return httpx.ErrNotFound
	}
	bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(bearer), []byte(key)) != 1 {
		return httpx.ErrForbidden
	}
	var b struct {
		hubproto.InboxNoticeInput
		Person    string `json:"person"`
		MachineID string `json:"machineId"`
		Key       string `json:"key"`
		Link      string `json:"link"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, hubproto.InboxNoticeMaxBody)
	if err := httpx.Decode(r, &b); err != nil {
		return err
	}
	b.Person = strings.ToLower(strings.TrimSpace(b.Person))
	bad := !b.InboxNoticeInput.Valid() || b.Person == "" || len(b.Person) > 254 || b.Key == "" || len(b.Key) > 120 ||
		(b.MachineID != "" && !machineID.MatchString(b.MachineID))
	if b.Link != "" {
		if u, err := url.Parse(b.Link); err != nil || u.Scheme != "https" || u.Host == "" || len(b.Link) > 500 {
			bad = true
		}
	}
	if bad {
		return httpx.New(http.StatusBadRequest, "invalid_request", "Invalid Inbox notice")
	}
	u, err := s.db.S().UserByEmail(r.Context(), b.Person)
	if errors.Is(err, store.ErrNotFound) || (err == nil && u.DisabledAt != nil) {
		return httpx.ErrNotFound
	}
	if err != nil {
		return err
	}
	if !s.notices.take(u.ID, s.now()) {
		return httpx.New(http.StatusTooManyRequests, "too_many_notices", "Too many Inbox notices for this person")
	}
	out := struct {
		Bell bool `json:"bell"`
		Push int  `json:"push"`
	}{}
	if s.bell != nil {
		out.Bell = s.bell(r.Context(), u.ID, u.Email, "inbox:"+b.Key, b.Title, b.Text, b.Link)
	}
	if b.MachineID != "" {
		out.Push = s.inboxPush(r, u, b.MachineID, b.InboxNoticeInput)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}

// inboxPush passes the notice to the runtime of the person's own machine, which pushes it to their devices; any
// refusal on the way is no push (0), the bell has it anyway.
func (s *Service) inboxPush(r *http.Request, u store.User, named string, in hubproto.InboxNoticeInput) int {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	id, err := s.launchMachine(ctx, u, named)
	if err != nil {
		return 0
	}
	m, err := s.admit(ctx, u.ID, id)
	if err != nil || s.trustedOnHub(ctx, m) != nil {
		return 0
	}
	if s.switches == nil || !s.switches.On(ctx, inboxTriageSwitch, u.Email, id) {
		return 0
	}
	var g hubproto.SessionGrant
	if err := s.reg.DoInto(ctx, id, hubproto.OpInboxTriageGrant, map[string]string{"subject": u.Email}, &g, grantTimeout); err != nil || g.Token == "" || g.CookieName == "" {
		return 0
	}
	prefix := "/api/platform"
	if got, ok := s.machineSettings(r, u, m); ok && got.platformAPI != "" {
		prefix = got.platformAPI
	}
	raw, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://runtime"+prefix+hubproto.InboxNoticeSuffix, bytes.NewReader(raw))
	if err != nil {
		return 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", runtimeCookie(g))
	res, err := s.transport(id).RoundTrip(req)
	if err != nil {
		return 0
	}
	defer res.Body.Close()
	var got struct {
		Sent int `json:"sent"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(http.MaxBytesReader(nil, res.Body, 4<<10)).Decode(&got) != nil {
		return 0
	}
	return got.Sent
}
