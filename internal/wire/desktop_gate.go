package wire

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/viewonly"
)

// desktopOpenGate projects the exact open gate for an admitted conversation. It
// does not return the snapshot, command arguments, or option preview HTML.
func (s *Server) desktopOpenGate(ctx context.Context, w http.ResponseWriter, conv, id string) {
	if viewonly.Watching(ctx) {
		refuse(w, RefuseForbidden)
		return
	}
	if len(id) > 256 || !ValidQuestionID(id) && !ValidPermissionID(id) {
		refuse(w, RefuseBadRequest)
		return
	}
	snapshot, err := s.Service.Conversation(ctx, conv)
	if err != nil {
		refuse(w, RefuseNotFound)
		return
	}
	gate := projectDesktopGate(snapshot, conv, id)
	if gate == nil {
		refuse(w, RefuseNotFound)
		return
	}
	writeJSON(w, http.StatusOK, gate)
}

func projectDesktopGate(snapshot ConvSnapshot, conv, id string) *hubproto.DesktopGate {
	for _, q := range snapshot.Questions {
		if q.ID != id || q.ConversationID != conv || q.State.K != GateStateOpen || len(q.Items) == 0 || len(q.Items) > 4 {
			continue
		}
		gate := &hubproto.DesktopGate{ID: id}
		for _, question := range q.Items {
			if len(question.Options) > 8 {
				return nil
			}
			item := hubproto.DesktopGateItem{
				Text: desktopGateText(question.Question, 400), Multi: question.Multi,
				Options: make([]hubproto.DesktopGateOption, 0, len(question.Options)),
			}
			for index, option := range question.Options {
				item.Options = append(item.Options, hubproto.DesktopGateOption{
					ID: strconv.Itoa(index), Label: desktopGateText(option.Label, 100),
				})
			}
			gate.Items = append(gate.Items, item)
		}
		return gate
	}
	for _, p := range snapshot.Permissions {
		if p.ID != id || p.ConversationID != conv || p.State.K != GateStateOpen || len(p.Options) == 0 || len(p.Options) > 8 {
			continue
		}
		item := hubproto.DesktopGateItem{Text: "Агент запрашивает разрешение"}
		if p.Tool != nil && *p.Tool != "" {
			item.Text += " · " + desktopGateText(*p.Tool, 100)
		}
		if (p.Kind == PermDialog || p.Kind == PermPlan) && p.PlanMD != nil {
			item.Text = desktopGateText(*p.PlanMD, 400)
		}
		for _, option := range p.Options {
			item.Options = append(item.Options, hubproto.DesktopGateOption{
				ID: option.ID, Label: desktopGateText(option.Label, 100), Scope: string(option.Scope),
			})
		}
		return &hubproto.DesktopGate{ID: id, Items: []hubproto.DesktopGateItem{item}}
	}
	return nil
}

func desktopGateText(value string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	return string(runes[:min(len(runes), limit)])
}
