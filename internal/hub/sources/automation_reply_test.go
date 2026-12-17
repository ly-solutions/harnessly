package sources_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors/telegram"
	"github.com/ly-solutions/harnessly/internal/connectors/telegram/replyspec"
	"github.com/ly-solutions/harnessly/internal/hub/hubtest"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Exercise both signed dispatch paths, including a hostile approved-action
// request originating on the very machine that holds the connection.
func TestAutomationReplyPrivateDispatch(t *testing.T) {
	ctx := context.Background()
	tg := &fakeTelegram{}
	var sends, actions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			tg.ServeHTTP(w, r)
			return
		}
		sends.Add(1)
		var body struct {
			Chat  int64 `json:"chat_id"`
			Reply struct {
				ID    int64 `json:"message_id"`
				Allow *bool `json:"allow_sending_without_reply"`
			} `json:"reply_parameters"`
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil || body.Chat != -123 || body.Reply.ID != 456 || body.Reply.Allow == nil || *body.Reply.Allow {
			t.Errorf("bad Telegram target %+v", body)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":789,"chat":{"id":-123},"reply_to_message":{"message_id":456}}}`))
	}))
	t.Cleanup(server.Close)
	old := telegram.API
	telegram.API = server.URL
	t.Cleanup(func() { telegram.API = old })
	r := newRig(t)
	r.prep = func(mc *machine) {
		mc.m.ConnField = func(context.Context, string, string) (string, error) { return "123456:fake", nil }
		mc.m.Caller = mc.m.NativeRead
	}
	c, src := r.connectionWith(map[string]string{"connector": telegram.ID, hubproto.ConfigOriginID: "cx-test", sources.SafePrefix + "token": "bot-token"}, `{}`)
	if err := r.svc.SetStateForTest(ctx, src.ID, hubproto.FrameState{Memo: json.RawMessage(`{"chat":77,"user":77,"groups":[{"id":-123,"title":"Group"}]}`)}); err != nil {
		t.Fatal(err)
	}
	holder := r.machine("")
	r.bound(c, holder)
	holder.ag.Handle(hubproto.OpConnCallPinned, func(h hubtest.Call) (any, error) {
		raw, _ := json.Marshal(h.Params)
		var call hubproto.ConnCall
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		return holder.m.Call(ctx, call), nil
	})
	holder.ag.Handle(hubproto.OpConnApprovedAction, func(h hubtest.Call) (any, error) {
		raw, _ := json.Marshal(h.Params)
		var call hubproto.ConnCall
		if err := json.Unmarshal(raw, &call); err != nil {
			return nil, err
		}
		actions.Add(1)
		if call.Tool != "reply" || call.Connection != c.ID || call.Version != c.Version || call.Epoch <= 0 || call.Chat != "" || !call.ViaHolder {
			t.Errorf("unexpected dispatch %+v", call)
		}
		if call.CallID == "legacy" {
			return hubproto.ConnCallResult{Outcome: hubproto.CallFailed, Error: "unknown action"}, nil
		}
		return holder.m.CallApproved(ctx, call, func(ctx context.Context, b hubproto.Binding, tool string, args json.RawMessage) (json.RawMessage, error) {
			return holder.m.NativeAct(ctx, b, call.Chat, tool, args)
		}), nil
	})
	tg.mu.Lock()
	tg.updates = append(tg.updates, map[string]any{"update_id": int64(1), "message": map[string]any{
		"chat": map[string]any{"id": -123, "type": "supergroup"}, "from": map[string]any{"id": 99, "first_name": "Guest"},
		"message_id": 456, "text": "Question?", "date": time.Now().Unix(),
	}})
	tg.mu.Unlock()
	r.eventually("the bot recorded a group question", func() bool { return len(r.events(c.ID)) == 1 })
	const thread, ext = "tg:-123", "-123:456"
	owner := r.owner.ID
	if text, err := r.svc.ReadAutomationMessage(ctx, owner, c.ID, thread, ext); err != nil || text != "Question?" {
		t.Fatalf("read %q %v", text, err)
	}
	if _, err := r.svc.ReadAutomationMessage(ctx, "other", c.ID, thread, ext); err == nil {
		t.Fatal("read by another owner")
	}
	if _, err := r.svc.ReadAutomationMessage(ctx, owner, c.ID, "tg:-222", ext); err == nil {
		t.Fatal("read in another group")
	}
	req := replyspec.Request{CallID: "stable", Version: c.Version, Thread: thread, Ext: ext, Text: "Answer"}
	raw, _ := json.Marshal(req)
	for _, op := range []string{hubproto.ConnOpCall, hubproto.ConnOpCallPinned, hubproto.ConnOpApprovedAction} {
		for _, tool := range []string{"reply", replyspec.ReadTool} {
			call := hubproto.ConnCall{Tool: tool, CallID: "stable", Connection: c.ID, Version: c.Version, ViaHolder: true, Args: raw}
			if status, _, _ := r.connPost(holder.ag, hubproto.ConnRequest{Op: op, Call: &call}); status != http.StatusForbidden {
				t.Fatalf("%s %s bypass: HTTP %d", op, tool, status)
			}
		}
	}
	for _, bad := range []struct {
		owner, call, thread, ext, body string
		version                        int64
	}{
		{"other", "stable", thread, ext, "x", c.Version},
		{owner, "stable", thread, ext, "x", c.Version + 1},
		{owner, "stable", thread, ext, "x", 0},
		{owner, "", thread, ext, "x", c.Version},
		{owner, strings.Repeat("x", 65), thread, ext, "x", c.Version},
		{owner, "stable", thread, "-123:0", "x", c.Version},
		{owner, "stable", "tg:-321", ext, "x", c.Version},
		{owner, "stable", "tg:77", "77:456", "x", c.Version},
		{owner, "stable", thread, ext, "   ", c.Version},
		{owner, "stable", thread, ext, strings.Repeat("x", 601), c.Version},
	} {
		if _, err := r.svc.ReplyAutomation(ctx, bad.owner, c.ID, bad.version, bad.call, bad.thread, bad.ext, bad.body); err == nil {
			t.Fatal("accepted invalid request")
		}
	}
	if actions.Load() != 0 || sends.Load() != 0 {
		t.Fatal("unauthorized dispatch")
	}
	if _, err := r.svc.ReplyAutomation(ctx, owner, c.ID, c.Version, "legacy", thread, ext, "Answer"); err == nil || actions.Load() != 1 || sends.Load() != 0 {
		t.Fatal("legacy holder fallback")
	}
	for range 2 {
		receipt, err := r.svc.ReplyAutomation(ctx, owner, c.ID, c.Version, "stable", thread, ext, "Answer")
		if err != nil || receipt != "789" {
			t.Fatalf("receipt %q %v", receipt, err)
		}
	}
	if _, err := r.svc.ReplyAutomation(ctx, owner, c.ID, c.Version, "stable", thread, ext, "Changed"); err == nil {
		t.Fatal("stale receipt accepted")
	}
	if sends.Load() != 1 {
		t.Fatalf("got %d Telegram writes", sends.Load())
	}
}
