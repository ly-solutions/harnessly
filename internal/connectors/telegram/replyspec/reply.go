// Package replyspec defines the private, version-pinned Telegram bot reply
// exchanged by the hub and holder. It is not a connector action catalog.
package replyspec

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const Tool = "reply"
const ReadTool = "automation_message"

type Message struct {
	ID     string `json:"id"`
	Thread string `json:"thread"`
	Text   string `json:"text"`
}

type Request struct {
	CallID  string `json:"callId"`
	Version int64  `json:"version"`
	Thread  string `json:"thread"`
	Ext     string `json:"ext"`
	Text    string `json:"text"`
}

type Receipt struct {
	MessageID   int64  `json:"messageId"`
	RequestHash string `json:"requestHash"`
}

// Hash binds the receipt to the exact request even if a holder has cached an
// earlier result for the same call ID.
func (r Request) Hash() string {
	raw, _ := json.Marshal(r)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

var callID = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_:.~-]{0,63}$`)

func (r Request) Valid() bool {
	_, _, ok := Target(r.Thread, r.Ext)
	return ok && r.Version > 0 && callID.MatchString(r.CallID) && utf8.ValidString(r.Text) &&
		strings.TrimSpace(r.Text) != "" && !strings.ContainsRune(r.Text, 0) && utf8.RuneCountInString(r.Text) <= 600
}

// Target admits only canonical numeric IDs from a single group message.
func Target(thread, ext string) (int64, int64, bool) {
	peer, msg, ok := strings.Cut(ext, ":")
	if !ok || thread != "tg:"+peer {
		return 0, 0, false
	}
	chat, err := strconv.ParseInt(peer, 10, 64)
	if err != nil || chat >= 0 || strconv.FormatInt(chat, 10) != peer {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(msg, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != msg {
		return 0, 0, false
	}
	return chat, id, true
}
