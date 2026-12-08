package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

type fakeFilterReader struct{ args map[string]string }

func (f *fakeFilterReader) ReadRouted(_ context.Context, id, tool string, args map[string]string) (string, error) {
	f.args = args
	return "6 messages of Учёба, the oldest first\n[-100:357215] HSE Info: Дедлайны • дз4 2026-12-06 23:59", nil
}

func TestDotFilterReadsTheChatOnTheMachine(t *testing.T) {
	rd := &fakeFilterReader{}
	var seen string
	ask := func(_ context.Context, model string, think bool, system, prompt string) (string, dotsignal.Spend, string, error) {
		seen = prompt
		return `{"p": 0.8}`, dotsignal.Spend{CostUSD: 0.0001, In: 900, Out: 6}, dotsignal.ViaOpenRouter, nil
	}
	ev, _ := json.Marshal(map[string]any{"type": "chat.message", "connection": "c1", "ext": "-100:357215"})
	a := runDotFilter(context.Background(), rd, ask, dotsignal.Request{Event: ev})
	if a.P != 0.8 || a.TokensIn != 900 || a.TokensOut != 6 || a.CostUSD != 0.0001 || a.Read != "chat" || a.Error != "" || rd.args["before"] != "357216" || rd.args["chat"] != "-100" {
		t.Fatalf("%+v %v", a, rd.args)
	}
	if !strings.Contains(seen, "дз4") || !strings.Contains(seen, "[-100:357215]") {
		t.Fatalf("prompt %q", seen)
	}
	ev, _ = json.Marshal(map[string]any{"type": "alert.state", "source": "mcp:conn_x", "facts": map[string]string{"state": "normal → pending", "server": "s"}})
	a = runDotFilter(context.Background(), rd, ask, dotsignal.Request{Event: ev, Model: dotsignal.ModelLuna})
	if a.Read != "facts" || !strings.Contains(seen, "state: normal → pending") || strings.Contains(seen, "server") || a.Model != dotsignal.ModelLuna {
		t.Fatalf("%+v %q", a, seen)
	}
}
