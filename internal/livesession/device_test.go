package livesession

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func parse(t *testing.T, s string) *jsvalue.Object {
	t.Helper()
	v, err := jsvalue.Parse([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return v.(*jsvalue.Object)
}

// The model reads the window in text (the elements with their refs) and the picture; structuredContent, which the CLIs
// would show it instead of both, is gone.
func TestModelReadsTheWindowAfterABatch(t *testing.T) {
	out := forModel("computer_act", parse(t, `{"content":[{"type":"text","text":"x"},{"type":"image","mimeType":"image/jpeg","data":"QQ=="}],
	 "structuredContent":{"batch_id":"b_1","state":"stopped","stopped_by":"refusal","actions":[
	  {"i":0,"op":"press","execution":"dispatched","effect":"confirmed"},
	  {"i":1,"op":"type","execution":"refused","effect":"none","error":{"code":"background_unavailable","reason":"only in front"}}],
	  "successor":{"state_id":"st_1.1.2.abcd","epoch":2,"root":{"window":7,"title":"Draft","name":"Mail","app":"com.apple.mail"},
	   "frame":{"width":800,"height":600},"complete":true,
	   "elements":[{"ref":"e1","role":"textfield","name":"To","value":"anna","enabled":true,"focused":true,"actions":["set_value"],"frame":{"x":1,"y":2,"w":3,"h":4}}]}}}`))
	if out.Has("structuredContent") {
		t.Fatal("structuredContent is left")
	}
	text := resultText(out)
	for _, want := range []string{"stopped by refusal", "0 press: dispatched, confirmed", "1 type: refused, background_unavailable: only in front",
		"state_id st_1.1.2.abcd", "picture 800x600", `e1 textfield «To» = "anna" focused [set_value] @1,2 3x4`} {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in:\n%s", want, text)
		}
	}
	if content := out.Array("content"); len(content) != 2 || content[1].(*jsvalue.Object).String("type") != "image" {
		t.Fatalf("the picture is lost: %v", content)
	}
}

// approver answers computer_act as the device does: needs_permission until the person decided, then the outcome.
type approver struct {
	asks   int
	decide func(ask int) string // "", "allow" or "deny"
	ids    []string
}

func (a *approver) call(_ context.Context, _, _, tool string, args *jsvalue.Object) *jsvalue.Object {
	if tool != "computer_act" {
		return jsvalue.NewObject("content", []any{})
	}
	a.asks++
	a.ids = append(a.ids, args.String("approval_id"))
	switch a.decide(a.asks) {
	case "allow":
		return jsvalue.NewObject("content", []any{}, "structuredContent", jsvalue.NewObject("batch_id", "b_1", "state", "done"))
	case "deny":
		return failure(hubproto.DeviceProtected, "The person refused this action")
	}
	out := failure(hubproto.DeviceNeedsPermission, "Needs the person's approval")
	out.Set("structuredContent", jsvalue.NewObject("code", hubproto.DeviceNeedsPermission, "permissionRequest",
		jsvalue.NewObject("requestId", "r-1", "kind", "computer_action", "target", "Mail · «Send»", "reason", "send")))
	return out
}

func TestAnApprovalIsWaitedOutWithTheSameCall(t *testing.T) {
	for _, c := range []struct {
		name, last, want string
		at               int
	}{{"allowed", "allow", "batch b_1: done", 3}, {"refused", "deny", "refused this action", 3}, {"no answer", "", "has not answered", 0}} {
		a := &approver{decide: func(ask int) string {
			if c.at > 0 && ask >= c.at {
				return c.last
			}
			return ""
		}}
		m := New(Config{CallDevice: a.call, ApprovalWait: 60 * time.Millisecond, ApprovalPoll: 5 * time.Millisecond})
		var asked []string
		args := parse(t, `{"state_id":"st_1","actions":[{"op":"press","ref":"e1"}]}`)
		out := forModel("computer_act", m.callApproved(t.Context(), "dv", "c", "computer_act", args, func(what string) { asked = append(asked, what) }))
		m.Close()
		if text := resultText(out); !strings.Contains(text, c.want) {
			t.Fatalf("%s: %s", c.name, text)
		}
		if text := resultText(out); c.name == "no answer" && (!strings.Contains(text, "Do not repeat") || strings.Contains(text, "task_ask")) {
			t.Fatalf("unsafe timeout advice: %s", text)
		}
		if len(asked) != 1 || asked[0] != "Mail · «Send» (send)" {
			t.Fatalf("%s: the journal heard %v", c.name, asked)
		}
		if a.ids[0] != "" || a.ids[1] != "r-1" || args.Has("approval_id") {
			t.Fatalf("%s: approval ids %q, the model's arguments %v", c.name, a.ids, args)
		}
	}
}

func TestApprovalReplacementDoesNotInviteAnotherAction(t *testing.T) {
	var ids []string
	m := New(Config{ApprovalWait: time.Second, ApprovalPoll: time.Millisecond,
		CallDevice: func(_ context.Context, _, _, _ string, args *jsvalue.Object) *jsvalue.Object {
			ids = append(ids, args.String("approval_id"))
			id := "first"
			if len(ids) > 1 {
				id = "replacement"
			}
			return jsvalue.NewObject("structuredContent", jsvalue.NewObject("code", hubproto.DeviceNeedsPermission, "permissionRequest",
				jsvalue.NewObject("requestId", id, "kind", "computer_action")))
		},
	})
	defer m.Close()
	asked := 0
	out := m.callApproved(t.Context(), "dv", "c", "computer_act", jsvalue.NewObject(), func(string) { asked++ })
	if len(ids) != 2 || ids[0] != "" || ids[1] != "first" || asked != 1 {
		t.Fatalf("approval replayed: %q, asks %d", ids, asked)
	}
	if msg := resultText(out); !strings.Contains(msg, "Do not repeat") || strings.Contains(msg, "task_ask") {
		t.Fatalf("unsafe retry advice: %s", msg)
	}
}
