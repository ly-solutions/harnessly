package wire

import (
	"net/http/httptest"
	"testing"
)

// A page of a build before the field refuses a record that has it: it gets the chat without it.
func TestHistoryGoneCap(t *testing.T) {
	if !CapsOf(httptest.NewRequest("GET", "/api/v2/socket?caps=modelswitch,historygone", nil)).HistoryGone {
		t.Fatal("caps=historygone not read")
	}
	older := AllCaps
	older.HistoryGone = false
	ev := ConversationUpsertEv{Conv: Conversation{ID: "tab-1", HistoryGone: true}}
	if old, changed := eventFor(ev, older); !changed || old.(ConversationUpsertEv).Conv.HistoryGone {
		t.Fatalf("an older page: %+v changed=%v", old, changed)
	}
	if _, changed := eventFor(ev, AllCaps); changed {
		t.Fatal("a page with the cap is given the event as it is")
	}
	snap := SnapshotFrame{Convs: &ConvsSnapshot{Conversations: []Conversation{{ID: "tab-1", HistoryGone: true}}}}
	if snapshotFor(snap, older).Convs.Conversations[0].HistoryGone || !snap.Convs.Conversations[0].HistoryGone {
		t.Fatal("the snapshot for an older page, or the one it was made of")
	}
	if !snapshotFor(snap, AllCaps).Convs.Conversations[0].HistoryGone {
		t.Fatal("a page with the cap does not learn of it")
	}
}
