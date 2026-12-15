package tgaccount

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/gotd/td/tg"
)

func TestReadMessageSetValidatesArguments(t *testing.T) {
	for _, ids := range []string{"", "0", "10,-2", "1.2", "1,,2", "2,2", "12:3", "9,8,09", "1,2147483648"} {
		if _, err := parseMessageSet(map[string]string{"chat": "-42", "ids": ids}); err == nil {
			t.Fatalf("accepted %q", ids)
		}
	}
	args := map[string]string{"ids": "2,8,10"}
	if _, err := parseMessageSet(args); err == nil {
		t.Fatal("missing chat")
	}
	args["chat"] = "-42"
	var values []string
	for i := 1; i <= 41; i++ {
		values = append(values, strconv.Itoa(i))
	}
	args["ids"] = strings.Join(values, ",")
	if _, err := parseMessageSet(args); err == nil {
		t.Fatal("too large")
	}
	args["ids"] = strings.Join(values[:40], ",")
	args["context"] = "6"
	if set, err := parseMessageSet(args); err != nil || len(set.ids) != 40 {
		t.Fatal(err)
	}
	for _, k := range []string{"topic", "context"} {
		args := map[string]string{"chat": "-42", "ids": "8,10", k: "-1"}
		if _, err := parseMessageSet(args); err == nil {
			t.Fatal("bad", k)
		}
	}
}

func TestReadMessageSetSelectsOnlySamePeerAndTopic(t *testing.T) {
	set, err := parseMessageSet(map[string]string{"chat": "-42", "ids": "31, 16, 23, 45, 50", "topic": "3", "context": "2"})
	if err != nil {
		t.Fatal(err)
	}
	makeMsg := func(chat int64, id, topic int) tg.NotEmptyMessage {
		return &tg.Message{ID: id, PeerID: &tg.PeerChat{ChatID: chat}, Message: fmt.Sprintf("body-%d", id), ReplyTo: &tg.MessageReplyHeader{ForumTopic: true, ReplyToMsgID: topic}}
	}
	page := []tg.NotEmptyMessage{makeMsg(42, 45, 3), makeMsg(42, 44, 3), makeMsg(42, 16, 3), makeMsg(42, 14, 3), makeMsg(42, 15, 4), makeMsg(42, 11, 3), makeMsg(42, 8, 3)}
	want := []tg.NotEmptyMessage{makeMsg(42, 23, 3), makeMsg(42, 23, 3), makeMsg(21, 31, 3), makeMsg(42, 12, 3), makeMsg(42, 50, 5)}
	_, _, missing := set.selectRows(-42, page, nil)
	if !slices.Equal(missing, []int{23, 31, 50}) {
		t.Fatal("wrong backfill", missing)
	}
	rows, prev, missing := set.selectRows(-42, page, want)
	if len(rows) != 3 || rows[0].GetID() != 16 || rows[1].GetID() != 23 || rows[2].GetID() != 45 {
		t.Fatal("wrong rows", len(rows))
	}
	if !slices.Equal(missing, []int{31, 50}) || len(prev) != 2 || prev[0].GetID() != 11 || prev[1].GetID() != 14 {
		t.Fatal("scope or earlier context", missing, len(prev))
	}
}
