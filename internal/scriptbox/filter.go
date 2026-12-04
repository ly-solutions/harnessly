package scriptbox

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/ly-solutions/harnessly/internal/designkit/kitadd"
)

// FilterRequest is an operation on a connection authorized by the caller of RunFilter.
type FilterRequest struct {
	Operation  string          `json:"operation"`
	Connection string          `json:"connection"`
	Target     string          `json:"target"`
	Args       json.RawMessage `json:"args"`
}

type FilterResult struct {
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
}

type FilterBroker func(context.Context, FilterRequest) (json.RawMessage, error)

const (
	filterCallLimit = 20
	filterTimeLimit = 10 * time.Second
)

// The synchronous bridge exchanges JSON strings and never exposes a host object or exception to the VM.
const filterRunner = `
'use strict';
const fs = require('fs');
const vm = require('vm');
const buf = Buffer.alloc(65536);
let pending = Buffer.alloc(0);
function read() {
  for (;;) {
    const end = pending.indexOf(10);
    if (end >= 0) {
      const line = pending.subarray(0, end).toString('utf8');
      pending = pending.subarray(end + 1);
      return line;
    }
    const n = fs.readSync(0, buf, 0, buf.length);
    if (!n) throw new Error('broker closed');
    pending = Buffer.concat([pending, buf.subarray(0, n)]);
  }
}
function write(obj) {
  const b = Buffer.from(JSON.stringify(obj) + '\n');
  for (let off = 0; off < b.length;) off += fs.writeSync(1, b, off);
}
function bridge(line) {
  try {
    write({ request: JSON.parse(line) });
    return read();
  } catch {
    return '{"error":true}';
  }
}
try {
  const inp = JSON.parse(read());
  const ctx = vm.createContext(Object.create(null), { codeGeneration: { strings: false, wasm: false } });
  ctx.bridge = bridge;
  ctx.input = JSON.stringify(inp.event);
  const setup = '(() => { const send = bridge; delete globalThis.bridge;' +
    'const parse = JSON.parse, stringify = JSON.stringify;' +
    'const invoke = (operation, connection, target, args) => {' +
    ' const r = parse(send(stringify({operation, connection, target, args})));' +
    ' if (r.error === true) throw new Error("connection read refused"); return r.value; };' +
    'globalThis.call = (connection, tool, args = {}) => invoke("call", connection, tool, args);' +
    'globalThis.api = (connection, method, path) => invoke("api", connection, method, path); })()';
  vm.runInContext(setup, ctx, { timeout: inp.timeout });
  const code = '(() => { const event = JSON.parse(input); delete globalThis.input;' +
    'const stringify = JSON.stringify; const filter = (' + inp.script + '); return stringify(filter(event)); })()';
  const result = vm.runInContext(code, ctx, { timeout: inp.timeout });
  write({result: JSON.parse(result)});
} catch {
  write({failed: true});
}
`

// RunFilter evaluates a filter with a wall-clock budget shared by the VM and its reads.
func RunFilter(ctx context.Context, o Options, script string, event any, broker FilterBroker) (FilterResult, error) {
	var zero FilterResult
	if len(script) > ScriptMax {
		return zero, errors.New("filter script exceeds size limit")
	}
	if !Available() {
		return zero, ErrUnavailable
	}
	bin, err := exec.LookPath("node")
	if err != nil {
		return zero, ErrUnavailable
	}
	if o.MemoryMB <= 0 {
		o.MemoryMB = DefaultMemoryMB
	}
	if len(o.Helper) == 0 {
		self, err := os.Executable()
		if err != nil {
			return zero, err
		}
		o.Helper = []string{self, kitadd.SandboxHelperArg}
	}

	limit := filterTimeLimit
	if o.Timeout > 0 && o.Timeout < limit {
		limit = o.Timeout
	}
	in, err := json.Marshal(map[string]any{"script": script, "event": event, "timeout": max(1, limit.Milliseconds())})
	if err != nil || len(in) > inputMax {
		return zero, errors.New("invalid or oversized filter input")
	}

	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := walled(ctx, o.Helper, bin, o.MemoryMB, filterRunner)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return zero, err
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return zero, err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return zero, err
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	if _, err := stdin.Write(append(in, '\n')); err != nil {
		return zero, fmt.Errorf("start filter: %w", err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), outputMax)
	encoder := json.NewEncoder(stdin)
	var refused error
	for calls := 0; scanner.Scan(); {
		var frame struct {
			Request *FilterRequest `json:"request"`
			Result  *FilterResult  `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &frame); err != nil {
			break
		}
		if frame.Request == nil {
			if refused != nil {
				return zero, refused
			}
			if frame.Result == nil {
				break
			}
			result := *frame.Result
			switch result.Decision {
			case "match", "skip", "unknown":
				if len(result.Reason) <= 1024 {
					return result, nil
				}
			}
			return zero, errors.New("invalid filter result")
		}
		calls++
		if calls > filterCallLimit {
			return zero, errors.New("filter connection call budget exceeded")
		}
		var value json.RawMessage
		if broker == nil {
			refused = errors.New("filter connection reads are unavailable")
		} else if refused == nil {
			value, refused = broker(ctx, *frame.Request)
			if refused == nil && (len(value) > outputMax || !json.Valid(value)) {
				refused = errors.New("invalid filter connection response")
			}
		}
		if refused != nil {
			return zero, refused
		}
		if err := encoder.Encode(map[string]any{"value": value}); err != nil {
			break
		}
	}
	if ctx.Err() != nil {
		return zero, fmt.Errorf("filter ran out of time: %w", ctx.Err())
	}
	return zero, errors.New("filter failed or returned no decision")
}
