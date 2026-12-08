package attachread

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Models are the OpenRouter models of the tasks. Cheap multimodal ones: a voice and a picture cost fractions of a cent.
// The fallback is tried when the first fails or answers nothing. Chosen by the eval in eval_test.go.
type Models struct {
	Speech, SpeechFallback string // audio in, the speech out
	Vision, VisionFallback string // pictures (and a pdf without a text layer) in, the description and the text out
	Text                   string // a long text boiled down
}

// Defaults (HRN-2035 eval, 30 attachments: accuracy against the price and the delay).
var defaultModels = Models{
	Speech: "google/gemini-3.1-flash-lite", SpeechFallback: "qwen/qwen3.8-omni-flash",
	Vision: "google/gemini-2.5-flash-lite", VisionFallback: "openai/gpt-6-luna",
	Text: "google/gemini-2.5-flash-lite",
}

func (m Models) fill() Models {
	d := defaultModels
	pick := func(v *string, def string, env string) {
		if x := strings.TrimSpace(os.Getenv(env)); x != "" {
			*v = x
		}
		if *v == "" {
			*v = def
		}
	}
	pick(&m.Speech, d.Speech, "ATTACH_MODEL_SPEECH")
	pick(&m.SpeechFallback, d.SpeechFallback, "ATTACH_MODEL_SPEECH_FALLBACK")
	pick(&m.Vision, d.Vision, "ATTACH_MODEL_VISION")
	pick(&m.VisionFallback, d.VisionFallback, "ATTACH_MODEL_VISION_FALLBACK")
	pick(&m.Text, d.Text, "ATTACH_MODEL_TEXT")
	return m
}

// run is the work on one item: the price it adds up to.
type run struct {
	e     *Engine
	owner string
	mu    sync.Mutex
	cost  float64
}

// fingerprint is the hash that names an item in the cache: the file's bytes, or the link's address.
func (it Item) fingerprint() (string, error) {
	h := sha256.New()
	h.Write([]byte(it.Kind))
	h.Write([]byte{0})
	if it.Kind == Link {
		if it.URL == "" {
			return "", errors.New("no url")
		}
		h.Write([]byte(it.URL))
		h.Write([]byte(it.Preview))
		return hex.EncodeToString(h.Sum(nil)), nil
	}
	f, err := os.Open(it.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Oversize says why an item is left out for its size or its length; "" when it is read.
func (it Item) Oversize() string {
	size := it.Size
	if it.Path != "" {
		if st, err := os.Stat(it.Path); err == nil && st.Size() > size {
			size = st.Size()
		}
	}
	switch it.Kind {
	case Voice:
		if size > MaxVoiceBytes || it.Seconds > MaxVoiceSec {
			return "too long"
		}
	case Video:
		if size > MaxVideoBytes || it.Seconds > MaxVideoSec {
			return "too long"
		}
	case Photo:
		if size > MaxPhotoBytes {
			return "too large"
		}
	case Document:
		if size > MaxDocBytes {
			return "too large"
		}
	}
	return ""
}

const (
	chatURL = "https://openrouter.ai/api/v1/chat/completions"
	// estimate of one call before its real price is known.
	callEstimate = 0.004
)

func (e *Engine) apiURL() string {
	if e.API != "" {
		return e.API
	}
	return chatURL
}

func (e *Engine) key(ctx context.Context) (string, error) {
	if e.Key != nil {
		return e.Key(ctx)
	}
	k := strings.TrimSpace(os.Getenv("OPENROUTER_API_KEY"))
	if k == "" {
		return "", errors.New("no OpenRouter key")
	}
	return k, nil
}

// part is one piece of the user's message of a call.
type part map[string]any

func textPart(s string) part { return part{"type": "text", "text": s} }

func imagePart(mime string, data []byte) part {
	return part{"type": "image_url", "image_url": map[string]string{"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}}
}

func audioPart(format string, data []byte) part {
	return part{"type": "input_audio", "input_audio": map[string]string{"data": base64.StdEncoding.EncodeToString(data), "format": format}}
}

func filePart(name, mime string, data []byte) part {
	return part{"type": "file", "file": map[string]string{"filename": name, "file_data": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}}
}

// ask makes one call of a model and gives its text. The day's budget is reserved before and settled after.
func (r *run) ask(ctx context.Context, model, system string, parts []part, maxTokens int, kind Kind) (string, error) {
	if !r.e.bud.reserve(r.owner, r.e.limitUSD(), callEstimate) {
		return "", errBudget
	}
	key, err := r.e.key(ctx)
	if err != nil {
		r.e.bud.settle(r.owner, string(kind), callEstimate, 0)
		return "", err
	}
	msgs := []map[string]any{}
	if system != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": system})
	}
	msgs = append(msgs, map[string]any{"role": "user", "content": parts})
	cctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	// A model that thinks by force (400 «Reasoning is mandatory») is asked again with the least thinking it allows and
	// room in the answer for it.
	var raw []byte
	var status int
	for attempt := 0; attempt < 2; attempt++ {
		reasoning, limit := map[string]any{"enabled": false}, maxTokens
		if attempt == 1 {
			reasoning, limit = map[string]any{"effort": "low"}, maxTokens*3+2000
		}
		body, _ := json.Marshal(map[string]any{"model": model, "messages": msgs, "max_tokens": limit, "temperature": 0,
			"reasoning": reasoning, "usage": map[string]bool{"include": true}})
		req, err := http.NewRequestWithContext(cctx, http.MethodPost, r.e.apiURL(), bytes.NewReader(body))
		if err != nil {
			r.e.bud.settle(r.owner, string(kind), callEstimate, 0)
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			r.e.bud.settle(r.owner, string(kind), callEstimate, 0)
			return "", err
		}
		raw, _ = io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		status = res.StatusCode
		if status == http.StatusBadRequest && attempt == 0 && bytes.Contains(raw, []byte("easoning is mandatory")) {
			continue
		}
		break
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			Cost float64 `json:"cost"`
		} `json:"usage"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &out)
	r.e.bud.settle(r.owner, string(kind), callEstimate, out.Usage.Cost)
	r.mu.Lock()
	r.cost += out.Usage.Cost
	r.mu.Unlock()
	if status != http.StatusOK {
		msg := out.Error.Message
		if msg == "" {
			msg = clip(string(raw), 160)
		}
		return "", fmt.Errorf("%s: %d %s", model, status, msg)
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("%s: empty answer", model)
	}
	return strings.TrimSpace(out.Choices[0].Message.Content), nil
}

// askChain tries the model, then the fallback; a spent budget stops the chain.
func (r *run) askChain(ctx context.Context, first, second, system string, parts []part, maxTokens int, kind Kind) (text, via string, err error) {
	tried := ""
	for _, m := range []string{first, second} {
		if m == "" || m == tried {
			continue
		}
		tried = m
		text, err = r.ask(ctx, m, system, parts, maxTokens, kind)
		if err == nil {
			return text, m, nil
		}
		if errors.Is(err, errBudget) || ctx.Err() != nil {
			return "", m, err
		}
	}
	return "", via, err
}
