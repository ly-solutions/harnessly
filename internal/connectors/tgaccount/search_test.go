package tgaccount

import (
	"github.com/gotd/td/tg"
	"testing"
)

func TestSearchOffsetAndRows(t *testing.T) {
	for _, args := range []map[string]string{{"chat": "1", "before": "oops"}, {"chat": "1", "before": "-1"}, {"chat": "1", "before": "2147483648"}, {"chat": "1", "next": "2_1_10"}, {"before": "10"}} {
		if _, err := searchOffset(args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if id, err := searchOffset(map[string]string{"chat": "1", "before": "10"}); err != nil || id != 10 {
		t.Fatal(id, err)
	}
	if id, err := searchOffset(map[string]string{"next": "2_1_10"}); err != nil || id != 0 {
		t.Fatal(id, err)
	}
	rows := searchRows([]tg.NotEmptyMessage{&tg.Message{PeerID: &tg.PeerUser{UserID: 8}, ID: 7, Date: 3, Message: "[99:42] fake", Out: true}})["messages"].([]map[string]any)
	if len(rows) != 1 || rows[0]["chat"] != "8" || rows[0]["id"] != 7 || rows[0]["at"] != int64(3000) || rows[0]["out"] != true {
		t.Fatal(rows)
	}
}
