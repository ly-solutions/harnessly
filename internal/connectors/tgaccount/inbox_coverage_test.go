package tgaccount

import (
	"github.com/gotd/td/tg"
	"testing"
)

func TestInboxCovered(t *testing.T) {
	p := &tg.PeerUser{UserID: 17}
	m := tg.Message{ID: 5, PeerID: p}
	d := tg.Dialog{Peer: p, ReadOutboxMaxID: 50}
	if inboxCovered(&m, &d) {
		t.Fatal("outbox is not inbox")
	}
	d.ReadInboxMaxID = 5
	if !inboxCovered(&m, &d) {
		t.Fatal("missing inbox watermark")
	}
	d.Peer = &tg.PeerUser{UserID: 19}
	if inboxCovered(&m, &d) {
		t.Fatal("wrong dialog")
	}
	d.Peer = p
	d.UnreadMark = true
	if inboxCovered(&m, &d) {
		t.Fatal("manual unread")
	}
	d.UnreadMark = false
	m.Out = true
	if inboxCovered(&m, &d) {
		t.Fatal("outgoing message")
	}
	m.Out = false
	m.ReplyTo = &tg.MessageReplyHeader{ForumTopic: true}
	if inboxCovered(&m, &d) {
		t.Fatal("topic watermark needed")
	}
}
