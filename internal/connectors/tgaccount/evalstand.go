package tgaccount

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/connectors"
)

// An eval stand has no Telegram: with RUNTIME_EVAL_TELEGRAM set, the account's reads answer from
// eval-chats.json in the connection's folder, written by the stand — the chats and messages of the scenario. Nothing
// else reads that file, and the variable is set only by the stand of `harnessly eval`.

const evalStandEnv = "RUNTIME_EVAL_TELEGRAM"

type evalChats struct {
	Chats []struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Unread int    `json:"unread,omitempty"`
		Last   string `json:"last,omitempty"`
	} `json:"chats"`
	// Messages by chat id, the oldest first.
	Messages map[string][]evalMessage `json:"messages"`
	Contacts []struct {
		ID, Name, Username string
	} `json:"contacts,omitempty"`
}

type evalMessage struct {
	ID      int    `json:"id"`
	From    string `json:"from"`
	Date    string `json:"date"`
	Text    string `json:"text"`
	ReplyTo int    `json:"replyTo,omitempty"`
	Read    bool   `json:"read,omitempty"`
	Topic   int    `json:"topic,omitempty"`
}

// evalStand reports whether this read is the stand's, and answers it.
func evalStand(in connectors.Instance, tool string, args map[string]string) (connectors.Result, bool, error) {
	if os.Getenv(evalStandEnv) == "" || in.Dir == "" {
		return connectors.Result{}, false, nil
	}
	raw, err := os.ReadFile(filepath.Join(in.Dir, "eval-chats.json"))
	if err != nil {
		return connectors.Result{}, false, nil
	}
	var f evalChats
	if err := json.Unmarshal(raw, &f); err != nil {
		return connectors.Result{}, true, err
	}
	chatOf := func(arg string) string {
		a := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(arg), "tg:"), "telegram:")
		for _, c := range f.Chats {
			if c.ID == a || strings.EqualFold(c.Title, a) || strings.Contains(strings.ToLower(c.Title), strings.ToLower(a)) && a != "" {
				return c.ID
			}
		}
		return a
	}
	line := func(chat string, m evalMessage) string {
		s := fmt.Sprintf("[%d] %s %s: %s", m.ID, m.Date, m.From, m.Text)
		if m.ReplyTo != 0 {
			s += fmt.Sprintf(" (reply to %d)", m.ReplyTo)
		}
		if m.Read {
			s += " (read)"
		}
		if chat != "" {
			s = "tg:" + chat + " " + s
		}
		return s
	}
	var b strings.Builder
	switch tool {
	case "me":
		b.WriteString("the account of this machine's person\n")
	case "chats":
		for _, c := range f.Chats {
			fmt.Fprintf(&b, "tg:%s\t%s\tunread %d\t%s\n", c.ID, c.Title, c.Unread, c.Last)
		}
	case "messages":
		id := chatOf(args["chat"])
		msgs, ok := f.Messages[id]
		if !ok {
			return connectors.Result{}, true, connectors.Sayf("no chat %q: see read chats", args["chat"])
		}
		n := limitOf(args, 20)
		if len(msgs) > n {
			msgs = msgs[len(msgs)-n:]
		}
		for _, m := range msgs {
			b.WriteString(line("", m) + "\n")
		}
	case "messages-by-id":
		set, err := parseMessageSet(args)
		if err != nil {
			return connectors.Result{}, true, err
		}
		id := chatOf(args["chat"])
		wanted := map[int]bool{}
		for _, n := range set.ids {
			wanted[n] = true
		}
		var targets, prior []evalMessage
		for _, m := range f.Messages[id] {
			if set.topic != 0 && m.Topic != set.topic {
				continue
			}
			if wanted[m.ID] {
				targets = append(targets, m)
				delete(wanted, m.ID)
			} else if m.ID < set.ids[0] && set.prior > 0 {
				prior = append(prior, m)
			}
		}
		if len(prior) > set.prior {
			prior = prior[len(prior)-set.prior:]
		}
		rows := []map[string]any{}
		for i, m := range append(prior, targets...) {
			b.WriteString(line(id, m) + "\n")
			rows = append(rows, map[string]any{"chat": id, "id": m.ID, "at": m.Date, "context": i < len(prior), "topic": m.Topic, "text": m.From + ": " + m.Text})
		}
		var missing []int
		for _, n := range set.ids {
			if wanted[n] {
				missing = append(missing, n)
			}
		}
		return connectors.Result{Text: fmt.Sprintf("%d of %d requested messages. Unavailable IDs: %v", len(targets), len(set.ids), missing), Data: b.String(), From: "telegram (eval stand)", Structured: map[string]any{"messages": rows, "missing": missing}}, true, nil
	case "message":
		id := chatOf(args["chat"])
		want, _ := strconv.Atoi(strings.TrimSpace(args["id"]))
		for _, m := range f.Messages[id] {
			if m.ID == want {
				b.WriteString(line(id, m) + "\n")
			}
		}
		if b.Len() == 0 {
			return connectors.Result{}, true, connectors.Sayf("no message %s in that chat", args["id"])
		}
	case "search":
		q := strings.ToLower(strings.TrimSpace(args["q"]))
		chats := make([]string, 0, len(f.Messages))
		if c := strings.TrimSpace(args["chat"]); c != "" {
			chats = append(chats, chatOf(c))
		} else {
			for id := range f.Messages {
				chats = append(chats, id)
			}
			sort.Strings(chats)
		}
		for _, id := range chats {
			for _, m := range f.Messages[id] {
				if q == "" || strings.Contains(strings.ToLower(m.Text+" "+m.From), q) {
					b.WriteString(line(id, m) + "\n")
				}
			}
		}
	case "contacts", "resolve", "user":
		q := strings.ToLower(strings.TrimSpace(args["q"] + args["username"] + args["id"]))
		for _, c := range f.Contacts {
			if q == "" || strings.Contains(strings.ToLower(c.Name+" @"+c.Username+" "+c.ID), strings.TrimPrefix(q, "@")) {
				fmt.Fprintf(&b, "tg:%s\t%s\t@%s\n", c.ID, c.Name, c.Username)
			}
		}
	default:
		return connectors.Result{}, true, connectors.Sayf("this read is not on the eval stand")
	}
	if b.Len() == 0 {
		b.WriteString("nothing\n")
	}
	return connectors.Result{Data: b.String(), From: "telegram (eval stand)"}, true, nil
}
