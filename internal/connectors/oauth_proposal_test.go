package connectors

import (
	"context"
	"testing"
	"time"
)

func TestProposeOAuthCompleteAndDecline(t *testing.T) {
	reset()
	s := newSvc(t, t.TempDir(), &memSafe{m: map[string]string{}})

	p := s.ProposeOAuth(
		"Google Calendar",
		T("Connect Google Calendar", "Подключить Google Calendar"),
		[]Pair{{Name: "Service", Value: "Google Calendar"}},
		"need calendar",
		By{Conv: "c1"},
		OAuthProposal{CatalogID: "google-calendar", Provider: "google", ServiceName: "Google Calendar"},
		nil,
	)
	if p.Action != "oauth" || p.OAuth == nil || p.OAuth.CatalogID != "google-calendar" {
		t.Fatalf("unexpected proposal: %+v", p)
	}
	if err := s.SetProposalOAuthServer(p.ID, "srv-1", true); err != nil {
		t.Fatalf("SetProposalOAuthServer: %v", err)
	}
	got, ok := s.GetProposal(p.ID)
	if !ok || got.OAuth == nil || got.OAuth.ServerID != "srv-1" || !got.OAuth.Made {
		t.Fatalf("GetProposal: ok=%v p=%+v", ok, got)
	}

	doneCh := make(chan Proposal, 1)
	go func() {
		w, _ := s.Wait(context.Background(), p.ID, 5*time.Second)
		doneCh <- w
	}()
	if err := s.CompleteProposal(p.ID, true, "connected work@gmail.com"); err != nil {
		t.Fatalf("CompleteProposal: %v", err)
	}
	select {
	case finished := <-doneCh:
		if finished.State != Done || finished.Result != "connected work@gmail.com" {
			t.Fatalf("unexpected finished proposal: %+v", finished)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not wake up after CompleteProposal")
	}

	// Decline triggers onDecline cleanup callback.
	cleaned := make(chan string, 1)
	p2 := s.ProposeOAuth(
		"Gmail",
		T("Add Gmail account", "Добавить аккаунт Gmail"),
		nil,
		"second mail",
		By{Conv: "c1"},
		OAuthProposal{CatalogID: "gmail", Provider: "google", ServerID: "srv-pending"},
		func(declined Proposal) {
			if declined.OAuth != nil {
				cleaned <- declined.OAuth.ServerID
			}
		},
	)
	if _, err := s.Answer(context.Background(), p2.ID, false); err != nil {
		t.Fatalf("Answer decline: %v", err)
	}
	select {
	case id := <-cleaned:
		if id != "srv-pending" {
			t.Fatalf("cleaned wrong server id: %q", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("onDecline was not called")
	}
}
