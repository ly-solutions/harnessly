package livesession

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"sync"
)

// rpc is a JSON-RPC connection of one message per line (codex app-server over stdio).
type rpc struct {
	w       io.Writer
	handler func(id json.RawMessage, method string, params json.RawMessage)

	wmu sync.Mutex

	mu      sync.Mutex
	next    int
	waiting map[string]chan rpcFrame
	done    chan struct{}
	ended   bool
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return "codex app-server: " + e.Message }

type rpcFrame struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

func newRPC(w io.Writer, handler func(id json.RawMessage, method string, params json.RawMessage)) *rpc {
	return &rpc{w: w, handler: handler, waiting: map[string]chan rpcFrame{}, done: make(chan struct{})}
}

// serve reads r until it ends; then every call that waits gets ErrCrashed.
func (c *rpc) serve(r io.Reader) {
	lines(r, func(line []byte) {
		var f rpcFrame
		if json.Unmarshal(line, &f) != nil || f.ID == nil && f.Method == "" {
			return
		}
		if f.Method != "" {
			if c.handler != nil {
				c.handler(f.ID, f.Method, f.Params)
			}
			return
		}
		c.mu.Lock()
		ch := c.waiting[string(f.ID)]
		delete(c.waiting, string(f.ID))
		c.mu.Unlock()
		if ch != nil {
			ch <- f
		}
	})
	c.mu.Lock()
	c.ended = true
	c.mu.Unlock()
	close(c.done)
}

func (c *rpc) write(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.w.Write(append(raw, '\n'))
	return err
}

func (c *rpc) call(ctx context.Context, method string, params, out any) error {
	c.mu.Lock()
	if c.ended {
		c.mu.Unlock()
		return ErrCrashed
	}
	c.next++
	id := c.next
	key := strconv.Itoa(id)
	ch := make(chan rpcFrame, 1)
	c.waiting[key] = ch
	c.mu.Unlock()
	req := map[string]any{"id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.write(req); err != nil {
		c.mu.Lock()
		delete(c.waiting, key)
		c.mu.Unlock()
		return ErrCrashed
	}
	select {
	case f := <-ch:
		if f.Error != nil {
			return f.Error
		}
		if out != nil && len(f.Result) > 0 {
			return json.Unmarshal(f.Result, out)
		}
		return nil
	case <-c.done:
		return ErrCrashed
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.waiting, key)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *rpc) notify(method string) error { return c.write(map[string]any{"method": method}) }

func (c *rpc) reply(id json.RawMessage, result any) error {
	return c.write(map[string]any{"id": id, "result": result})
}

func (c *rpc) replyError(id json.RawMessage, message string) error {
	return c.write(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": message}})
}

func isRPCRefusal(err error) bool {
	var e *rpcError
	return errors.As(err, &e)
}
