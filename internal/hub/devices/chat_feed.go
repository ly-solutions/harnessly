package devices

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/hub/link"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/safego"
)

// ChatsChanged wakes desktop links for the owner of a history replica frame.
// The replica is the same source the browser uses for the chat sidebar.
func (s *Service) ChatsChanged(user string) {
	s.feedMu.Lock()
	defer s.feedMu.Unlock()
	for _, wake := range s.feedWatch[user] {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (s *Service) startChatFeed(l *link.Link, dev store.Device) {
	s.feedMu.Lock()
	links := s.feedWatch[dev.UserID]
	if links == nil {
		links = make(map[*link.Link]chan struct{})
		s.feedWatch[dev.UserID] = links
	}
	if links[l] != nil {
		s.feedMu.Unlock()
		return
	}
	wake := make(chan struct{}, 1)
	links[l] = wake
	s.feedMu.Unlock()

	safego.Go("desktop chat feed", func() {
		defer func() {
			s.feedMu.Lock()
			defer s.feedMu.Unlock()
			delete(s.feedWatch[dev.UserID], l)
			if len(s.feedWatch[dev.UserID]) == 0 {
				delete(s.feedWatch, dev.UserID)
			}
		}()
		s.runChatFeed(l, dev, wake)
	})
}

func (s *Service) runChatFeed(l *link.Link, dev store.Device, wake <-chan struct{}) {
	// On replicated hubs, this also picks up frames handled by a different replica
	// and changes of admission before continuing to show the person's chats.
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var sent []byte
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		allowed := s.onFor(ctx, dev.UserID)
		if !allowed {
			cancel()
			// Remove previously shown names and statuses even if this session lost access.
			ctx, cancel = context.WithTimeout(context.Background(), 3*time.Second)
			_ = l.CallInto(ctx, hubproto.OpDeviceChatFeed, hubproto.DeviceChatFeed{Chats: []hubproto.DesktopChat{}}, nil)
			cancel()
			l.Close(websocket.StatusPolicyViolation, "device tools disabled")
			return
		}
		feed := hubproto.DeviceChatFeed{Chats: []hubproto.DesktopChat{}}
		var err error
		if s.d.ChatFeed != nil {
			feed, err = s.d.ChatFeed(ctx, dev.UserID)
		}
		if err == nil {
			wire, _ := json.Marshal(feed)
			if !bytes.Equal(wire, sent) && l.CallInto(ctx, hubproto.OpDeviceChatFeed, feed, nil) == nil {
				sent = wire
			}
		}
		cancel()
		select {
		case <-l.Done():
			return
		case <-ticker.C:
		case <-wake:
			settle := time.NewTimer(300 * time.Millisecond)
			select {
			case <-l.Done():
				settle.Stop()
				return
			case <-settle.C:
			}
		}
	}
}
