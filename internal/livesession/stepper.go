package livesession

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// StepImage is a picture in a step's message.
type StepImage struct {
	MediaType string
	Data      []byte
}

// StepMessage is one message of a step's conversation.
type StepMessage struct {
	Role   string // user or assistant
	Text   string
	Images []StepImage
}

// Planner asks the model once: the system prompt and the messages, its whole answer back.
type Planner func(ctx context.Context, system string, messages []StepMessage) (string, error)

// Stepper is the slow live session: a model that cannot hold a warm session with tools (Antigravity) is asked once per
// step, cold, and answers with the one tool to call as JSON; the runtime calls it and asks again with the result.
type Stepper struct {
	Ask Planner
	Who Payer
	// Keep is how many earlier messages a step is sent with (0: 8).
	Keep int
}

func (s *Stepper) Payer() Payer {
	p := s.Who
	p.Slow = true
	return p
}

func (s *Stepper) Warm(ctx context.Context) error { return nil }
func (s *Stepper) Close()                         {}

// stepProtocol tells a model without tools how to call them.
const stepProtocol = `

You have no tools of your own: each answer of yours is exactly one JSON object and nothing else, either
{"tool": "<name>", "arguments": {...}} to call one of the tools below, or {"say": "<your last words>"} to end your turn.
The tool's result comes as the next message. The tools:
`

func (s *Stepper) Start(ctx context.Context, spec RunSpec, sink Sink) (Run, error) {
	defs, _ := json.Marshal(spec.ToolDefs)
	r := &stepRun{s: s, spec: spec, sink: sink, system: SystemPrompt + stepProtocol + string(defs)}
	r.history = []StepMessage{{Role: "user", Text: spec.Prompt}}
	r.begin()
	return r, nil
}

type stepRun struct {
	s      *Stepper
	spec   RunSpec
	sink   Sink
	system string

	mu      sync.Mutex
	history []StepMessage
	queued  []string
	cancel  context.CancelFunc
	running bool
	closed  bool
}

func (r *stepRun) begin() {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	r.cancel, r.running = cancel, true
	r.mu.Unlock()
	safego.Go("live session steps", func() { r.loop(ctx) })
}

// loop asks step after step until the model ends its turn, calls task_ask or task_finish, or is interrupted.
func (r *stepRun) loop(ctx context.Context) {
	keep := r.s.Keep
	if keep <= 0 {
		keep = 8
	}
	end := func(text string, err error) {
		r.mu.Lock()
		r.running = false
		closed := r.closed
		r.mu.Unlock()
		if !closed {
			r.sink.Ended(text, err)
		}
	}
	for {
		r.mu.Lock()
		if len(r.queued) > 0 {
			r.history = append(r.history, StepMessage{Role: "user", Text: strings.Join(r.queued, "\n\n")})
			r.queued = nil
		}
		msgs := window(r.history, keep)
		r.mu.Unlock()
		answer, err := r.s.Ask(ctx, r.system, msgs)
		if ctx.Err() != nil {
			end("", nil)
			return
		}
		if err != nil {
			end("", err)
			return
		}
		name, args, say := parseStep(answer)
		r.mu.Lock()
		r.history = append(r.history, StepMessage{Role: "assistant", Text: strings.TrimSpace(answer)})
		r.mu.Unlock()
		if name == "" {
			end(say, nil)
			return
		}
		r.sink.Step()
		out := r.spec.Tools(ctx, name, args)
		text, images := stepResult(out)
		r.mu.Lock()
		r.history = append(r.history, StepMessage{Role: "user", Text: "Result of " + name + ":\n" + text, Images: images})
		r.mu.Unlock()
		if name == "task_ask" || name == "task_finish" {
			end(say, nil)
			return
		}
	}
}

// window is the first message (the goal) and the last keep ones; only the newest picture is sent.
func window(h []StepMessage, keep int) []StepMessage {
	out := []StepMessage{h[0]}
	rest := h[1:]
	if len(rest) > keep {
		rest = rest[len(rest)-keep:]
	}
	// The window begins with the person's side: an answer of the model's first is dropped.
	if len(rest) > 0 && rest[0].Role == "assistant" {
		rest = rest[1:]
	}
	out = append(out, rest...)
	seen := false
	for i := len(out) - 1; i >= 0; i-- {
		if len(out[i].Images) == 0 {
			continue
		}
		if seen {
			out[i].Images = nil
		}
		seen = true
	}
	return out
}

// parseStep reads a step's answer: a tool to call with its arguments, or the last words.
func parseStep(answer string) (string, *jsvalue.Object, string) {
	s := strings.TrimSpace(answer)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "```json"), "```")
	s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		if v, err := jsvalue.Parse([]byte(s[i : j+1])); err == nil {
			if o, ok := v.(*jsvalue.Object); ok {
				if name := o.String("tool"); name != "" {
					args := o.Object("arguments")
					if args == nil {
						args = jsvalue.NewObject()
					}
					return name, args, ""
				}
				if say := o.String("say"); say != "" {
					return "", nil, say
				}
			}
		}
	}
	return "", nil, strings.TrimSpace(answer)
}

// stepResult is a tool result as the next message: its text and its pictures.
func stepResult(out *jsvalue.Object) (string, []StepImage) {
	if out == nil {
		return "", nil
	}
	var texts []string
	var images []StepImage
	for _, item := range out.Array("content") {
		c, ok := item.(*jsvalue.Object)
		if !ok {
			continue
		}
		switch c.String("type") {
		case "text":
			texts = append(texts, c.String("text"))
		case "image":
			if data, err := base64.StdEncoding.DecodeString(c.String("data")); err == nil {
				images = append(images, StepImage{MediaType: c.String("mimeType"), Data: data})
			}
		}
	}
	if sc := out.Object("structuredContent"); sc != nil {
		texts = append(texts, string(jsvalue.Stringify(sc, "")))
	}
	return strings.Join(texts, "\n"), images
}

// Send: a correction goes with the next step; after the turn ended it starts the next one.
func (r *stepRun) Send(text string) error {
	r.mu.Lock()
	r.queued = append(r.queued, text)
	running := r.running
	r.mu.Unlock()
	if !running {
		r.begin()
	}
	return nil
}

func (r *stepRun) Interrupt() error {
	r.mu.Lock()
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (r *stepRun) Close() {
	r.mu.Lock()
	r.closed = true
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
