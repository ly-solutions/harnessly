package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

type nativeBatchReader interface {
	ReadNativeFields(context.Context, string, string, map[string]string) (map[string]any, error)
}

type filterBatchRow struct {
	Chat    string
	ID      int
	Topic   int
	Context bool
	At      string
	Text    string
}

// local IDs only exist for one model call. Resolve them against the
// trusted input list, never a sender's text, a numeric suffix or a reply.
type focusedBatch struct {
	messages []dotsignal.BatchMessage
	previous []string
	ids      map[string]string
	missing  []dotsignal.Segment
}

func (b focusedBatch) restore(a *dotsignal.Answer) {
	for i, seg := range a.Segments {
		resolved := make([]string, 0, len(seg.IDs))
		for _, id := range seg.IDs {
			if ext, ok := b.ids[id]; ok {
				resolved = append(resolved, ext)
			}
		}
		a.Segments[i].IDs = resolved
	}
	a.Segments = append(a.Segments, b.missing...)
	a.Read = "targeted_chat"
}

func batchData(text string, limit int) string {
	clean := strings.Join(strings.Fields(text), " ")
	r := []rune(clean)
	if len(r) > limit {
		clean = string(r[:limit]) + "…"
	}
	return connectors.Untrusted("Telegram", clean)
}

// Typed reads retain the requested peer and topic. With an older machine
// the previous history reader is still available. A denied read cannot
// silently select another account.
func focusTelegram(ctx context.Context, rd filterReader, events []filterEvent) (*focusedBatch, error) {
	reader, ok := rd.(nativeBatchReader)
	if !ok || len(events) == 0 || events[0].Source != "telegram-account" || events[0].Connection == "" {
		return nil, nil
	}
	invalid := errors.New("invalid or mixed message batch")
	if len(events) > 40 {
		return nil, invalid
	}
	first := events[0]
	chat, _, _ := strings.Cut(first.Ext, ":")
	peer, err := strconv.ParseInt(chat, 10, 64)
	if err != nil || peer == 0 || strconv.FormatInt(peer, 10) != chat {
		return nil, invalid
	}
	args := map[string]string{"chat": chat, "context": strconv.Itoa(dotFilterBefore)}
	topic := 0
	if first.Thread != "" && first.Thread != "tg:"+chat {
		value, present := strings.CutPrefix(first.Thread, "tg:"+chat+":")
		topic, err = strconv.Atoi(value)
		if !present || err != nil || topic < 1 || strconv.Itoa(topic) != value {
			return nil, invalid
		}
		args["topic"] = value
	}
	byID := map[int]bool{}
	var keys []string
	earliest := int(^uint(0) >> 1)
	for _, e := range events {
		p, k, found := strings.Cut(e.Ext, ":")
		n, err := strconv.Atoi(k)
		if !found || p != chat || err != nil || n < 1 || n > 1<<31-1 || strconv.Itoa(n) != k || byID[n] || e.Source != first.Source || e.Type != "chat.message" || e.Connection != first.Connection || e.Thread != first.Thread {
			return nil, invalid
		}
		earliest = min(earliest, n)
		byID[n] = true
		keys = append(keys, k)
	}
	args["ids"] = strings.Join(keys, ",")
	data, err := reader.ReadNativeFields(ctx, first.Connection, "messages-by-id", args)
	if errors.Is(err, connectors.ErrUnknownTool) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("message set unavailable")
	}
	raw, err := json.Marshal(data["messages"])
	if err != nil || data["messages"] == nil {
		return nil, errors.New("missing message set")
	}
	var rows []filterBatchRow
	if json.Unmarshal(raw, &rows) != nil || len(rows) > len(events)+dotFilterBefore {
		return nil, invalid
	}
	b := &focusedBatch{ids: map[string]string{}}
	targets := map[int]filterBatchRow{}
	previous := map[int]int{}
	seen := map[int]bool{}
	for _, r := range rows {
		if r.Chat != chat || r.ID < 1 || seen[r.ID] || r.Topic != topic {
			continue
		}
		seen[r.ID] = true
		if _, err := time.Parse(time.RFC3339, r.At); err != nil || strings.TrimSpace(r.Text) == "" {
			continue
		}
		if r.Context {
			if r.ID < earliest && len(b.previous) < dotFilterBefore {
				previous[r.ID] = len(b.previous)
				b.previous = append(b.previous, batchData(r.At+" "+r.Text, 500))
			}
		} else if byID[r.ID] {
			targets[r.ID] = r
		}
	}
	// Link only to another validated input or a context row of this
	// same account and topic. Sender-supplied text is never an ID map.
	labels := map[int]string{}
	for _, k := range keys {
		n, _ := strconv.Atoi(k)
		if _, ok := targets[n]; ok {
			labels[n] = "m" + strconv.Itoa(len(labels)+1)
		}
	}
	labelled := map[int]bool{}
	for i, e := range events {
		n, _ := strconv.Atoi(keys[i])
		r, found := targets[n]
		if !found {
			b.missing = append(b.missing, dotsignal.Segment{IDs: []string{e.Ext}, P: 1, Route: dotsignal.RouteNew, Fallback: dotsignal.MissingInput})
			continue
		}
		id := labels[n]
		b.ids[id] = e.Ext
		actor := "Telegram"
		parent, err := strconv.Atoi(e.Facts["reply_to"])
		if err == nil && parent > 0 && parent < n && strconv.Itoa(parent) == e.Facts["reply_to"] && e.Facts["msg"] == keys[i] && e.Facts["forwarded"] != "true" {
			if label := labels[parent]; label != "" {
				actor += " · ответ на " + label
			} else if j, ok := previous[parent]; ok {
				label := "контекст " + strconv.Itoa(j+1)
				if !labelled[j] {
					b.previous[j] = label + " · " + b.previous[j]
					labelled[j] = true
				}
				actor += " · ответ на " + label
			}
		}
		b.messages = append(b.messages, dotsignal.BatchMessage{ID: id, At: r.At, Actor: actor, Text: batchData(r.Text, 1050)})
	}
	return b, nil
}
