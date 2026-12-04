package proxy

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Live gate details stay on the runtime. Look them up under the owner's session,
// with one short budget for this feed. Offline and older runtimes leave the
// existing chat link available without sending incomplete choices.
func (s *Service) fillDesktopGates(ctx context.Context, owner string, chats []hubproto.DesktopChat) {
	type query struct {
		index int
		chat  hubproto.DesktopChat
		id    string
	}
	type answer struct {
		index int
		gate  *hubproto.DesktopGate
	}
	var queries []query
	for index, chat := range chats {
		id := chat.QuestionID
		if id == "" {
			id = chat.PermissionID
		}
		if chat.Online && id != "" {
			queries = append(queries, query{index: index, chat: chat, id: id})
		}
	}
	if len(queries) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	user, err := s.db.S().UserByID(ctx, owner)
	if err != nil || user.DisabledAt != nil {
		return
	}
	work := make(chan query, len(queries))
	answers := make(chan answer, len(queries))
	for _, item := range queries {
		work <- item
	}
	close(work)
	for range min(len(queries), 4) {
		go func() {
			for item := range work {
				if ctx.Err() != nil {
					return
				}
				answers <- answer{index: item.index, gate: s.readDesktopGate(ctx, user, item.chat, item.id)}
			}
		}()
	}
	for range queries {
		select {
		case result := <-answers:
			chats[result.index].Gate = result.gate
		case <-ctx.Done():
			return
		}
	}
}

func (s *Service) readDesktopGate(ctx context.Context, user store.User, chat hubproto.DesktopChat, id string) *hubproto.DesktopGate {
	machine, err := s.admit(ctx, user.ID, chat.MachineID)
	if err != nil || machine.CreatedBy != user.ID || machine.Holder() != user.ID || s.trustedOnHub(ctx, machine) != nil {
		return nil
	}
	params := url.Values{"id": {id}}
	path := "/api/v2/conversations/" + url.PathEscape(chat.ConversationID) + "/desktop-gate?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil
	}
	if public, err := url.Parse(s.cfg.PublicURL); err == nil {
		req.Host = public.Host
	}
	req.RemoteAddr = "127.0.0.1:0"
	rec := &pageRecorder{header: make(http.Header)}
	s.forward(rec, req, user, machine)
	var gate hubproto.DesktopGate
	if rec.status != http.StatusOK || rec.body.Len() > 32<<10 || json.Unmarshal(rec.body.Bytes(), &gate) != nil || gate.ID != id {
		return nil
	}
	return &gate
}
