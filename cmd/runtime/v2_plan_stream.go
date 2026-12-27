package main

import (
	"encoding/json"
	"strings"
)

// claudePlanStream reads Claude Code's stream-json output: each text delta goes to onDelta as it comes (or the whole
// text of a message when the CLI sent no deltas); the result says how it ended.
type claudePlanStream struct {
	finalOnly bool
	sawDelta  bool
	result    *struct {
		isError bool
		text    string
	}
}

func (s *claudePlanStream) line(raw []byte, onDelta func(string)) {
	var ev struct {
		Type  string `json:"type"`
		Event struct {
			Type  string `json:"type"`
			Delta struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"delta"`
		} `json:"event"`
		Message struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
		IsError    bool   `json:"is_error"`
		Subtype    string `json:"subtype"`
		StopReason string `json:"stop_reason"`
		Result     string `json:"result"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	if s.finalOnly && ev.Type != "result" {
		return
	}
	switch ev.Type {
	case "stream_event":
		if ev.Event.Type == "content_block_delta" && ev.Event.Delta.Type == "text_delta" && ev.Event.Delta.Text != "" {
			s.sawDelta = true
			onDelta(ev.Event.Delta.Text)
		}
	case "assistant":
		if s.sawDelta {
			return
		}
		for _, c := range ev.Message.Content {
			if c.Type == "text" && c.Text != "" {
				onDelta(c.Text)
			}
		}
	case "result":
		if s.finalOnly && (ev.Subtype != "" && ev.Subtype != "success" ||
			ev.StopReason != "" && ev.StopReason != "end_turn" && ev.StopReason != "stop_sequence") {
			ev.IsError = true
		}
		s.result = &struct {
			isError bool
			text    string
		}{ev.IsError, ev.Result}
	}
}

// codexPlanStream reads `codex exec --json`: an agent message's text as it is told (exec says a message whole when it
// is done), and the error a turn failed with.
type codexPlanStream struct {
	finalOnly bool
	final     string
	sent      map[string]string
	failure   string
}

func (s *codexPlanStream) line(raw []byte, onDelta func(string)) {
	var ev struct {
		Type string `json:"type"`
		Item struct {
			ID    string `json:"id"`
			Type  string `json:"type"`
			Text  string `json:"text"`
			Phase string `json:"phase"`
		} `json:"item"`
		Message string `json:"message"`
		Error   struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch ev.Type {
	case "item.started", "item.updated", "item.completed":
		if ev.Item.Type != "agent_message" || ev.Type == "item.started" && !s.finalOnly {
			return
		}
		if s.finalOnly {
			// A completed item can rewrite its earlier prefix, including UTF-8.
			// Commentary is never the suggestion, and a pending item is incomplete.
			if ev.Item.Phase != "commentary" {
				s.final = ""
				if ev.Type == "item.completed" {
					s.final = ev.Item.Text
				}
			}
			return
		}
		if s.sent == nil {
			s.sent = map[string]string{}
		}
		// An update repeats the message so far: only what is new goes on.
		have := s.sent[ev.Item.ID]
		if delta, ok := strings.CutPrefix(ev.Item.Text, have); ok && delta != "" {
			onDelta(delta)
			s.sent[ev.Item.ID] = ev.Item.Text
		}
	case "turn.completed":
		// A successful retry supersedes the earlier transport error.
		s.failure = ""
	case "turn.failed":
		s.final = ""
		s.failure = ev.Error.Message
	case "error":
		s.final = ""
		s.failure = ev.Message
	}
}
