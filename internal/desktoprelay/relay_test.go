package desktoprelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestClaudeRelayDoesNotReplayAnUnconfirmedWrite(t *testing.T) {
	var writes atomic.Int32
	relay, err := Open(t.Context(), func(ctx context.Context, req hubproto.DeviceExecRequest) (hubproto.DeviceExecReply, error) {
		switch req.Action {
		case "open":
			return hubproto.DeviceExecReply{Session: "handle", Directory: "/workspace"}, nil
		case "write":
			if writes.Add(1) != 1 {
				t.Error("executor tool write replayed")
			}
			return hubproto.DeviceExecReply{}, errors.New("after dispatch")
		case "close":
			return hubproto.DeviceExecReply{Closed: true}, nil
		default:
			t.Error("unexpected executor call " + req.Action)
			return hubproto.DeviceExecReply{}, nil
		}
	}, "claude", "conv")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	raw := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"Write"}}`
	response, err := http.Post(relay.URL, "application/json", strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || !bytes.Contains(body, []byte(`"id":7`)) || !bytes.Contains(body, []byte(hubproto.DeviceOutcomeUnknown)) || writes.Load() != 1 {
		t.Fatalf("unexpected result for a lost reply: %s (%v)", body, err)
	}
}

func TestCodexRelayPreservesMessagesInBothDirections(t *testing.T) {
	reply := make(chan json.RawMessage, 1)
	relay, err := Open(t.Context(), func(ctx context.Context, req hubproto.DeviceExecRequest) (hubproto.DeviceExecReply, error) {
		if req.Conversation != "conv" {
			t.Error("wrong conversation")
		}
		switch req.Action {
		case "open":
			return hubproto.DeviceExecReply{Session: "handle", Directory: "/workspace"}, nil
		case "write":
			reply <- req.Message
			return hubproto.DeviceExecReply{}, nil
		case "read":
			select {
			case frame := <-reply:
				return hubproto.DeviceExecReply{Messages: []json.RawMessage{frame}}, nil
			case <-ctx.Done():
				return hubproto.DeviceExecReply{}, ctx.Err()
			}
		default:
			return hubproto.DeviceExecReply{Closed: true}, nil
		}
	}, "codex", "conv")
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, relay.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.CloseNow()
	message := []byte(`{"id":1,"method":"initialize","params":{"clientName":"test"}}`)
	if err := socket.Write(ctx, websocket.MessageText, message); err != nil {
		t.Fatal(err)
	}
	_, got, err := socket.Read(ctx)
	if err != nil || !bytes.Equal(got, message) {
		t.Fatalf("relay changed the frame: %s (%v)", got, err)
	}
}

func TestCodexProcessDoesNotForwardVMEnvironment(t *testing.T) {
	frame := portableCodexFrame([]byte(`{"id":2,"method":"process/start","params":{"argv":["true"],"env":{"EXAMPLE_KEY":"private fixture"}}}`))
	var result struct {
		Params struct {
			Args []string          `json:"argv"`
			Env  map[string]string `json:"env"`
		} `json:"params"`
	}
	if json.Unmarshal(frame, &result) != nil || len(result.Params.Env) != 0 || len(result.Params.Args) != 1 {
		t.Fatal("process arguments or environment were routed incorrectly")
	}
}
