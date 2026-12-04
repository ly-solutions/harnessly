// Package desktoprelay bridges one trusted VM chat to an explicit Mac executor.
package desktoprelay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

const (
	maxFrame    = 4 << 20
	segmentSize = 32 << 10
)

type Call func(context.Context, hubproto.DeviceExecRequest) (hubproto.DeviceExecReply, error)

type Relay struct {
	URL       string
	Directory string

	call     Call
	request  hubproto.DeviceExecRequest
	activeAt atomic.Int64
	closed   sync.Once
	serial   sync.Mutex
	peer     atomic.Bool
	server   *http.Server
	cancel   context.CancelFunc
	ctx      context.Context
}

func Open(ctx context.Context, call Call, provider, conversation string) (*Relay, error) {
	if provider != "codex" && provider != "claude" {
		return nil, errors.New("Mac tools are available to Codex and Claude Code")
	}
	req := hubproto.DeviceExecRequest{Action: "open", Provider: provider, Conversation: conversation}
	opened, err := call(ctx, req)
	if err != nil {
		return nil, err
	}
	if opened.Session == "" || opened.Directory == "" {
		return nil, errors.New("the Mac returned an invalid executor session")
	}
	req.Session = opened.Session
	lifetime, cancel := context.WithCancel(context.Background())
	relay := &Relay{Directory: opened.Directory, call: call, request: req, cancel: cancel, ctx: lifetime}
	relay.touch()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		relay.Close()
		return nil, err
	}
	path := "/executor/" + rand.Text()
	mux := http.NewServeMux()
	if provider == "codex" {
		relay.URL = "ws://" + listener.Addr().String() + path
		mux.Handle("GET "+path, http.HandlerFunc(relay.codex))
	} else {
		relay.URL = "http://" + listener.Addr().String() + path
		mux.Handle("POST "+path, http.HandlerFunc(relay.claude))
	}
	relay.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, BaseContext: func(net.Listener) context.Context { return lifetime }}
	go func() { _ = relay.server.Serve(listener) }()
	go relay.watch()
	return relay, nil
}

func (r *Relay) Alive() bool { return r.ctx.Err() == nil }

func (r *Relay) touch() { r.activeAt.Store(time.Now().UnixNano()) }

func (r *Relay) watch() {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-tick.C:
			if time.Since(time.Unix(0, r.activeAt.Load())) > 2*time.Minute {
				r.Close()
				return
			}
		}
	}
}

func (r *Relay) Close() {
	r.closed.Do(func() {
		r.cancel()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if r.server != nil {
				if err := r.server.Shutdown(ctx); err != nil {
					_ = r.server.Close()
				}
			}
			_, _ = r.exchange(ctx, "close", nil)
		}()
	})
}

func (r *Relay) exchange(ctx context.Context, action string, data json.RawMessage) (hubproto.DeviceExecReply, error) {
	req := r.request
	req.Action = action
	req.Message = data
	return r.call(ctx, req)
}

func (r *Relay) sendFrame(ctx context.Context, frame json.RawMessage) error {
	if len(frame) <= segmentSize {
		_, err := r.exchange(ctx, "write", frame)
		return err
	}
	if len(frame) > maxFrame {
		return errors.New("executor message exceeds the frame limit")
	}
	request := r.request
	request.Action = "write_segment"
	for offset := 0; offset < len(frame); offset += segmentSize {
		end := min(offset+segmentSize, len(frame))
		request.Segment = base64.StdEncoding.EncodeToString(frame[offset:end])
		request.Final = end == len(frame)
		if _, err := r.call(ctx, request); err != nil {
			return err
		}
	}
	return nil
}

func (r *Relay) codex(w http.ResponseWriter, req *http.Request) {
	if !r.peer.CompareAndSwap(false, true) {
		http.Error(w, "The Mac executor is already connected", http.StatusConflict)
		return
	}
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		r.peer.Store(false)
		return
	}
	defer c.CloseNow()
	defer r.Close()
	c.SetReadLimit(maxFrame)
	// One browser session can have many requests in flight. Transport failure ends
	// the link, leaving the originating CLI to check state before further input.
	failed := make(chan struct{})
	go func() {
		defer close(failed)
		defer r.Close()
		for {
			format, frame, err := c.Read(r.ctx)
			if err != nil || format != websocket.MessageText || !json.Valid(frame) {
				return
			}
			r.touch()
			if err := r.sendFrame(r.ctx, portableCodexFrame(frame)); err != nil {
				return
			}
		}
	}()
	for {
		r.touch()
		reply, err := r.exchange(r.ctx, "read", nil)
		if err != nil || reply.Closed {
			break
		}
		for _, message := range reply.Messages {
			if err := c.Write(r.ctx, websocket.MessageText, message); err != nil {
				return
			}
		}
	}
	r.Close()
	<-failed
}

// A hosted CLI can attach the VM's inherited environment to process/start.
// A personal Mac should inherit neither its credentials nor its machine paths.
func portableCodexFrame(frame json.RawMessage) json.RawMessage {
	var envelope struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(frame, &envelope) != nil || envelope.Method != "process/start" {
		return frame
	}
	var request map[string]json.RawMessage
	var params map[string]json.RawMessage
	if json.Unmarshal(frame, &request) != nil || json.Unmarshal(request["params"], &params) != nil || params == nil {
		return frame
	}
	params["env"] = json.RawMessage("{}")
	request["params"], _ = json.Marshal(params)
	out, _ := json.Marshal(request)
	return out
}

func (r *Relay) claude(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	raw, err := io.ReadAll(http.MaxBytesReader(w, req.Body, maxFrame))
	var v struct {
		ID json.RawMessage `json:"id"`
	}
	if err != nil || json.Unmarshal(raw, &v) != nil || len(bytes.TrimSpace(raw)) == 0 || bytes.TrimSpace(raw)[0] != '{' {
		http.Error(w, "invalid executor message", http.StatusBadRequest)
		return
	}
	r.serial.Lock()
	defer r.serial.Unlock()
	r.touch()
	if err := r.sendFrame(req.Context(), raw); err != nil {
		r.remoteError(w, v.ID, err)
		return
	}
	if len(v.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	for req.Context().Err() == nil {
		r.touch()
		reply, err := r.exchange(req.Context(), "read", nil)
		if err != nil || reply.Closed {
			r.remoteError(w, v.ID, err)
			return
		}
		for _, message := range reply.Messages {
			var got struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(message, &got) == nil && bytes.Equal(got.ID, v.ID) {
				_, _ = w.Write(message)
				return
			}
		}
	}
	r.Close()
}

func (r *Relay) remoteError(w http.ResponseWriter, id json.RawMessage, err error) {
	r.Close()
	message := "Mac executor response was interrupted. Check state before sending input."
	if err != nil && strings.HasPrefix(err.Error(), hubproto.DeviceNeedsPermission) {
		message = "The Mac executor permission expired."
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{
		"code": -32000, "message": message,
		"data": map[string]string{"code": hubproto.DeviceOutcomeUnknown},
	}})
}
