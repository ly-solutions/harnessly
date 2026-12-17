package hubproto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode"
)

// ReadWitness contains no verbatim transcript. Each span is one source item:
// a quote cannot be assembled by joining two unrelated records.
type ReadWitness struct {
	// Anchor is a fingerprint of a unique object reached through a verified
	// link, e.g. the parent of a Telegram reply. Never include chat text.
	Anchor string   `json:"anchor,omitempty"`
	Hit    bool     `json:"hit"`
	Spans  []string `json:"spans,omitempty"`
}

func wordFingerprints(run, text string, limit int) (string, int) {
	var b strings.Builder
	n := 0
	for _, word := range strings.Fields(strings.ToLower(text)) {
		word = strings.TrimFunc(word, func(r rune) bool { return unicode.IsPunct(r) && r != '@' && r != '#' })
		if word == "" {
			continue
		}
		n++
		if n > limit {
			break
		}
		sum := sha256.Sum256([]byte("dot-read-v1\x00" + run + "\x00" + word))
		b.WriteByte('.')
		b.WriteString(hex.EncodeToString(sum[:12]))
	}
	return b.String(), n
}

func Witness(run string, texts ...string) ReadWitness {
	var w ReadWitness
	left := 2048
	for _, s := range texts {
		if left <= 0 {
			break
		}
		if fp, n := wordFingerprints(run, s, left); fp != "" {
			w.Spans = append(w.Spans, fp)
			w.Hit = true
			left -= n
		}
	}
	return w
}

func AnchoredWitness(run, object string, texts ...string) ReadWitness {
	w := Witness(run, texts...)
	if object != "" {
		if fp, n := wordFingerprints(run, object, 1); n == 1 {
			w.Anchor = fp
		}
	}
	return w
}

func (w ReadWitness) Contains(run, quote string) bool {
	return w.ContainsFor(run, "", quote)
}

// ContainsFor rejects stitching the object from one result to a quote
// from another. A verified link may supply the object for all its replies.
func (w ReadWitness) ContainsFor(run, object, quote string) bool {
	if !w.Hit || run == "" {
		return false
	}
	fp, n := wordFingerprints(run, quote, 128)
	if n < 1 || n > 128 {
		return false
	}
	subject, count := wordFingerprints(run, object, 1)
	if object != "" && count != 1 {
		return false
	}
	for _, span := range w.Spans {
		if strings.Contains(span, fp) && (object == "" || subject == w.Anchor || strings.Contains(span, subject)) {
			return true
		}
	}
	return false
}

// ConnectorWitness is constructed by the runtime from the actual return of a
// read operation. The CLI has no route for submitting a witness or an outcome.
type ConnectorWitness struct {
	RunID           string      `json:"runId,omitempty"`
	Proof           string      `json:"proof,omitempty"`
	Connection      string      `json:"connection"`
	Tool            string      `json:"tool"`
	ArgumentsDigest string      `json:"argumentsDigest"`
	Result          ReadWitness `json:"result"`
	Status          string      `json:"status"`
}

// ReadReceiptID extracts only the opaque receipt returned by the hub.
// Never derive a reference from a connector's untrusted response text.
// The hub still verifies ownership, run and quoted words at write time.
func ReadReceiptID(ack []byte) string {
	var out struct {
		Evidence string `json:"evidence"`
	}
	if json.Unmarshal(ack, &out) != nil {
		return ""
	}
	id, ok := strings.CutPrefix(out.Evidence, "ev_")
	if !ok || len(id) != 24 {
		return ""
	}
	if _, err := hex.DecodeString(id); err != nil {
		return ""
	}
	return out.Evidence
}

func ConnectorArgumentsDigest(args map[string]string) string {
	if args == nil {
		args = map[string]string{}
	}
	raw, _ := json.Marshal(args)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}
