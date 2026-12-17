package dot

import (
	"context"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// An urgent message of Dot goes to the person twice: into the bell of the hub and, the same short text, into
// their own Telegram, which the hub reaches through their Telegram connection's holder, so it rings while the laptop
// sleeps. An alarm that wakes with no machine of the person on line is urgent by itself; a worker reports the outcome
// "urgent" by UrgentRule.

// UrgentRule is when a worker marks its message urgent; the worker's prompt carries it.
const UrgentRule = `outcome "urgent" только если: до события 3 часа или меньше, красный main, или горит обещание человека ` +
	`(срок сегодня, его ждут). Тогда то же короткое сообщение уйдёт ему в Telegram. Всё остальное — не "urgent".`

// telegramWait bounds the push: the holder answers in seconds, the alarm ticker must not wait for a stuck one.
const telegramWait = 20 * time.Second

// ringBell puts a Metis notification into the person's hub bell (Notification Center, desktop/browser notification,
// and unread indicator on Metis) without pushing to Telegram.
func (s *Service) ringBell(ctx context.Context, userID, key, title, body string) bool {
	if s.d.Bell == nil || strings.TrimSpace(key) == "" {
		return false
	}
	u, err := s.d.DB.S().UserByID(ctx, userID)
	if err != nil {
		return false
	}
	title = strings.TrimSpace(title)
	if title == "" || title == "Дот" {
		title = "Метис"
	}
	return s.d.Bell(ctx, userID, u.Email, "sparkles", key, title, bellPreview(body), "/dot")
}

// phoneWait bounds the push to one machine.
const phoneWait = 15 * time.Second

// ringPhone rings the bell and pushes the news to the person's phones and computers: a reminder, a question, an
// important message. A bell alone shows only in an open page.
func (s *Service) ringPhone(ctx context.Context, userID, key, title, body string) {
	s.ringBell(ctx, userID, key, title, body)
	s.pushPhone(ctx, userID, key, title, body)
}

// pushPhone asks every connected machine of the person to push: each holds the devices that subscribed on it. The same
// tag on two machines is one notification on a device. It does not wait: the alarm ticker must not hang on a machine.
func (s *Service) pushPhone(ctx context.Context, userID, key, title, body string) {
	if s.d.Links == nil || strings.TrimSpace(key) == "" || strings.TrimSpace(body) == "" {
		return
	}
	title = strings.TrimSpace(title)
	if title == "" || title == "Дот" {
		title = "Метис"
	}
	params := map[string]any{"title": title, "body": bellPreview(body), "tag": key}
	for _, id := range s.ownMachines(ctx, userID) {
		if s.d.Links.Get(id) == nil {
			continue
		}
		go func() {
			pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), phoneWait)
			defer cancel()
			if _, err := s.d.Links.Do(pctx, id, hubproto.OpDotNotify, params, phoneWait); err != nil && s.d.Log != nil {
				s.d.Log.Info("dot phone push", "machine", id, "error", err)
			}
		}()
	}
}

// ringUrgent rings the bell and the phone and pushes the text to Telegram; it reports whether Telegram took it (the message's
// TelegramSentAt), the bell is the hub's own and never fails the push.
func (s *Service) ringUrgent(ctx context.Context, userID, key, title, body string) bool {
	s.ringPhone(ctx, userID, key, title, body)
	if s.d.Telegram == nil {
		return false
	}
	tctx, cancel := context.WithTimeout(ctx, telegramWait)
	defer cancel()
	return s.d.Telegram(tctx, userID, telegramText(title, body))
}

func bellPreview(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			return clip(s, 240)
		}
	}
	return clip(strings.TrimSpace(body), 240)
}

// telegramText is the push: the title on its own line unless the text already starts with it.
func telegramText(title, body string) string {
	title, body = strings.TrimSpace(title), strings.TrimSpace(body)
	if title == "" || title == "Дот" || title == "Метис" || strings.HasPrefix(body, title) {
		return body
	}
	return title + "\n" + body
}
