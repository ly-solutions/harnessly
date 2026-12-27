package prompts

import (
	"encoding/json"
	"io"
	"os"
	"strings"
)

type transcriptEntry struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Operation string          `json:"operation"`
	Content   json.RawMessage `json:"content"`
	Message   *struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	Attachment *struct {
		Type        string          `json:"type"`
		CommandMode string          `json:"commandMode"`
		Prompt      json.RawMessage `json:"prompt"`
		Timestamp   string          `json:"timestamp"`
	} `json:"attachment"`
}

type contentBlock struct {
	Type      string  `json:"type"`
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	ToolUseID string  `json:"tool_use_id"`
	Text      *string `json:"text"`
}

func jsonString(raw json.RawMessage) (string, bool) {
	var s string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &s) != nil {
		return "", false
	}
	return s, true
}

func (e *transcriptEntry) blocks() []contentBlock {
	if e.Message == nil || len(e.Message.Content) == 0 || e.Message.Content[0] != '[' {
		return nil
	}
	var raw []json.RawMessage
	if json.Unmarshal(e.Message.Content, &raw) != nil {
		return nil
	}
	out := make([]contentBlock, 0, len(raw))
	for _, r := range raw {
		var b contentBlock
		_ = json.Unmarshal(r, &b)
		out = append(out, b)
	}
	return out
}

// promptText is a user record's prompt: its string content, or its text blocks joined by a space.
func (e *transcriptEntry) promptText() (string, bool) {
	if e.Message == nil {
		return "", false
	}
	if s, ok := jsonString(e.Message.Content); ok {
		return s, true
	}
	var texts []string
	for _, b := range e.blocks() {
		if b.Type == "text" && b.Text != nil {
			texts = append(texts, *b.Text)
		}
	}
	return strings.Join(texts, " "), len(texts) > 0
}

const transcriptTailBytes = 1 << 20

// ReadTranscriptTail is the last megabyte of a transcript as lines, the first (possibly cut) one dropped when the file is
// longer; false when it cannot be read.
func ReadTranscriptTail(path string) ([]string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, false
	}
	size := st.Size()
	length := min(size, transcriptTailBytes)
	buf := make([]byte, length)
	if _, err := f.ReadAt(buf, size-length); err != nil && err != io.EOF {
		return nil, false
	}
	lines := strings.Split(string(buf), "\n")
	if size > length {
		lines = lines[1:]
	}
	return lines, true
}
