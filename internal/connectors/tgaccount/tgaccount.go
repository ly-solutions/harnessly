// Package tgaccount is the connector «Telegram account» (docs/connectors.md): the person's own Telegram account through
// MTProto (github.com/gotd/td), so that the agent reads their chats and, after their yes on the card, writes as them.
// The Telegram bot connector (package telegram) stays the channel between harnessly and the person; this one is the
// person's own account.
//
//   - Connect: api_id and api_hash of the person's own app (my.telegram.org → API development tools), the hash in the
//     safe, checked by asking Telegram for a sign-in code. Then the page shows a QR code (Step.Image) that the person
//     scans in Telegram on the phone (Settings → Devices → Link Desktop Device); a cloud password, when the account has
//     one, is an optional secret field. The session is a file of the connection's folder on the machine (0600), gone
//     with the connection; removing the connection signs this device out of Telegram (Forgetter).
//   - Source: the account's updates (gotd's updates manager, its state kept beside the session, so a restart catches up
//     with getDifference). A message in a private chat, a mention or a reply in a group (or every message but channels,
//     by the connection's choice) is a chat.message event without its text; the text is read on the machine.
//   - Reads: chats (the dialogs with unread counts), messages (a chat's history), message (one, an event's ref), search,
//     me. Everything read comes marked as data, not instructions.
//   - Actions: send writes as the person, after their yes on the card; note writes to the person's own Saved Messages
//     at once (Direct: it reaches only them), limited per hour. Both send a picture or a file of this machine too
//     (file=, media.go): a photo or a document, the text as its caption.
package tgaccount

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	"rsc.io/qr"

	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

// ID names the connector.
const ID = "telegram-account"

// EventMessage is a new message in one of the person's chats; the other events are what happens to a message
// (events.go).
const EventMessage = "chat.message"

// What the connection turns into events.
const (
	eventsDirect = "direct"
	eventsAll    = "all"
	eventsNone   = "none"
)

const (
	// loginIdle is how long the sign-in waits for the page to ask for its code again before it stops.
	loginIdle = 2 * time.Minute
	// retryAfter is how long a problem of the sign-in stays shown before a new code is made.
	retryAfter = 20 * time.Second
	// notesPerHour is how many notes to the person's Saved Messages one connection writes in an hour.
	notesPerHour = 20
	textMax      = 4096
	limitMax     = 100
)

// pause is the wait of a source before the account is signed in, and after a lost session.
var pause = 3 * time.Second

// Recheck, when set, checks a connection again once its sign-in is done, so that its account label becomes the
// person's name. The runtime sets it.
var recheck atomic.Pointer[func(id string)]

// SetRecheck sets what runs when a connection signed in.
func SetRecheck(f func(id string)) { recheck.Store(&f) }

type accountConn struct{}

func init() { connectors.Register(accountConn{}) }

func (accountConn) Spec() connectors.Spec {
	anchor := connectors.Arg{Name: "anchor", Summary: "numeric chat ID already pinned in the folder"}
	chat := connectors.Arg{Name: "chat", Required: true,
		Summary: "@username, +phone, \"me\" (Saved Messages) or the id from chats"}
	at := connectors.Arg{Name: "at", Summary: "send later: a time with its zone (2026-12-24T09:00:00+03:00) or a wait (+90m, +2h, +3d); Telegram keeps it in the chat's scheduled messages"}
	format := connectors.Arg{Name: "format", Summary: "markdown (default): **bold**, __italic__, `code`, [text](https://…), ||spoiler||, lines starting \"> \" are a quote and \">> \" on its first line makes it open on a tap; html: Telegram HTML; plain: as written"}
	file := connectors.Arg{Name: "file",
		Summary: "the absolute path of a picture, video or file on this machine, usually in the chat's folder: a JPEG, PNG or WebP picture up to 10 MB goes as a photo, MP4/MOV/WebM as a video, anything else as a file (up to 200 MB); text is then its caption, at most 1024 characters"}
	as := connectors.Arg{Name: "as", Summary: "\"file\": send a picture or video as a document, uncompressed; \"photo\" (default for pictures); \"video\" (default for MP4/MOV/WebM)"}
	return connectors.Spec{
		ID:    ID,
		Kind:  connectors.Chat,
		Title: connectors.T("Telegram account", "Telegram-аккаунт"),
		Summary: connectors.T("Your own account: the agent reads your chats and writes as you after your yes",
			"Ваш собственный аккаунт: агент читает ваши чаты и пишет от вашего имени после вашего «да»"),
		SignIn: connectors.T("Two steps: enter the api_id and api_hash of your own app from my.telegram.org and press Connect, then "+
			"scan the QR code that appears here from Telegram on your phone",
			"Два шага: введите api_id и api_hash своего приложения с my.telegram.org и нажмите «Подключить», затем "+
				"отсканируйте QR-код, который появится здесь, из Telegram на телефоне"),
		Fields: []connectors.Field{
			{ID: "apiId", Type: connectors.FieldNumber, Label: connectors.T("api_id", "api_id"),
				Hint: connectors.T("my.telegram.org → API development tools: create an app, it gives api_id and api_hash",
					"my.telegram.org → API development tools: создайте приложение, там api_id и api_hash"),
				Placeholder: "1234567"},
			{ID: "apiHash", Type: connectors.FieldPassword, Secret: true, Label: connectors.T("api_hash", "api_hash"),
				Placeholder: "0123456789abcdef0123456789abcdef"},
			{ID: "password", Type: connectors.FieldPassword, Secret: true, Optional: true,
				Label: connectors.T("Cloud password", "Облачный пароль"),
				Hint: connectors.T("Only if the account has two-step verification: Telegram asks it after the QR code",
					"Только если в аккаунте включена двухэтапная проверка: Telegram спросит его после QR-кода")},
			{ID: "events", Type: connectors.FieldChoice, Default: eventsDirect,
				Label: connectors.T("Events of new messages", "События о новых сообщениях"),
				Hint: connectors.T("They go to the hub's rules and the inbox without the text; the text is kept sealed to you in the hub's journal. Your own messages go from every chat",
					"Уходят в правила хаба и во «Входящие» без текста; текст лежит в журнале хаба зашифрованным под вас. Ваши собственные сообщения идут из всех чатов"),
				Choices: []connectors.Choice{
					{Value: eventsDirect, Label: connectors.T("Private chats and mentions", "Личные чаты и упоминания")},
					{Value: eventsAll, Label: connectors.T("Every chat but channels", "Все чаты, кроме каналов")},
					{Value: eventsNone, Label: connectors.T("None", "Никаких")},
				}},
		},
		Events: []string{EventMessage, EventEdited, EventPoll, EventReaction, EventDeleted, EventPinned, EventRead},
		Tools: []connectors.Tool{
			{Name: "chats", Summary: "the chats of the account, the archived ones too, the latest first: id, title, unread count, last message date",
				Args: []connectors.Arg{{Name: "limit", Summary: "how many, 30 by default, at most 1000"},
					{Name: "unread", Summary: "\"true\": only chats with unread messages"}}},
			{Name: "messages", Summary: "the last messages of a chat, the oldest first",
				Args: []connectors.Arg{chat, {Name: "limit", Summary: "how many, 20 by default, at most 100"},
					{Name: "before", Summary: "a message id: only messages older than it"}}},
			{Name: "message", Summary: "one message by its chat and id (an event's ref)",
				Args: []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}}},
			{Name: "messages-by-id", Summary: "exact messages in one chat by their numbers, even with gaps. Lists unavailable numbers separately. Leaves messages unread",
				Args: []connectors.Arg{chat, {Name: "ids", Required: true, Summary: "one to 40 distinct positive message numbers, separated by commas"},
					{Name: "topic", Summary: "restrict to this forum topic number"},
					{Name: "context", Summary: "up to 6 earlier messages for context, default 0"}}},
			{Name: "search", Summary: "messages with these words, in one chat or in all of them",
				Args: []connectors.Arg{{Name: "q", Required: true, Summary: "the words"},
					{Name: "chat", Summary: "a chat as in messages; all chats when empty"},
					{Name: "limit", Summary: "how many, 20 by default, at most 100"},
					{Name: "before", Summary: "in one chat: only messages older than this id (the last answer names it)"},
					{Name: "next", Summary: "in all chats: the next page, as the last answer names it"}}},
			{Name: "me", Summary: "who the connection signs in as"},
			{Name: "members", Summary: "the people of a group or channel: id, name, role",
				Args: []connectors.Arg{chat, {Name: "limit", Summary: "how many, 50 by default, at most 200"},
					{Name: "q", Summary: "channels and supergroups: part of a name or @username"}}},
			{Name: "user", Summary: "a person's profile: name, @username, about, status, phone when visible",
				Args: []connectors.Arg{{Name: "who", Required: true, Summary: "@username, +phone or id"}}},
			{Name: "resolve", Summary: "a @username, t.me link or +phone into the id to use as chat=",
				Args: []connectors.Arg{{Name: "who", Required: true, Summary: "@username, t.me/name, +phone or id"}}},
			{Name: "poll-info", Summary: "a poll in full: options with votes and, when it is not anonymous, who voted for what",
				Args: []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id of the poll"}}},
			{Name: "folders", Summary: "custom chat folders with ordered pinned chat IDs, optionally filtered by pinned anchor", Args: []connectors.Arg{anchor}},
			{Name: "pinned", Summary: "the pinned messages of a chat, the latest first",
				Args: []connectors.Arg{chat, {Name: "limit", Summary: "how many, 20 by default"}}},
			{Name: "reactions", Summary: "who reacted to a message and with what",
				Args: []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"},
					{Name: "limit", Summary: "how many, 50 by default"}}},
			{Name: "contacts", Summary: "the person's contacts: id, name, @username, phone",
				Args: []connectors.Arg{{Name: "q", Summary: "part of a name, @username or phone"},
					{Name: "limit", Summary: "how many, 100 by default"}}},
			{Name: "media", Summary: "save the photo or file of a message to a file on this machine, the answer names its path",
				Args: []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}}},
			{Name: "understand", Summary: "what a message's attachment and link say as text: a voice or a round video as speech, a photo as a description and its text, a document as its text, a link as its page",
				Args: []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}}},
			{Name: "topics", Summary: "the topics of a forum supergroup: id, title; read one with messages and its topic",
				Args: []connectors.Arg{chat, {Name: "limit", Summary: "how many, 50 by default"}}},
		},
		Actions: []connectors.Action{
			{Name: "send", Summary: "write a message, or send a photo or a file, as the person",
				Title: connectors.T("Write in Telegram as you", "Написать в Telegram от вашего имени"),
				Args: []connectors.Arg{chat, {Name: "text", Summary: "the message, or the caption of the file; required without a file"}, format,
					file, as, {Name: "reply", Summary: "the id of the message to answer"}, at},
				Recipients: []string{"chat"}},
			{Name: "poll", Summary: "send a real Telegram poll as the person; options are separated by |",
				Title: connectors.T("Send a poll in Telegram as you", "Отправить опрос в Telegram от вашего имени"),
				Args: []connectors.Arg{chat, {Name: "question", Required: true, Summary: "the question, at most 255 characters"},
					{Name: "options", Required: true, Summary: "2 to 12 options separated by | (or by new lines), each at most 100 characters"},
					{Name: "multiple", Summary: "true (default): several options may be chosen; false: one"},
					{Name: "anonymous", Summary: "false (default): voters are public; true: anonymous"},
					{Name: "reply", Summary: "the id of the message to answer"}, at},
				Recipients: []string{"chat"}},
			{Name: "delete", Summary: "delete the person's own messages (messages of others are refused)",
				Title: connectors.T("Delete your messages in Telegram", "Удалить ваши сообщения в Telegram"),
				Args: []connectors.Arg{chat, {Name: "id", Summary: "the message id; give id or ids"},
					{Name: "ids", Summary: "several message ids separated by commas, at most 100"},
					{Name: "revoke", Summary: "true (default): delete for everyone; false: only for the person (private chats and small groups)"}},
				Recipients: []string{"chat"}},
			{Name: "edit", Summary: "change the text of the person's own message",
				Title:      connectors.T("Edit your message in Telegram", "Изменить ваше сообщение в Telegram"),
				Args:       []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}, {Name: "text", Required: true, Summary: "the new text"}, format},
				Recipients: []string{"chat"}},
			{Name: "forward", Summary: "forward messages to another chat",
				Title:      connectors.T("Forward in Telegram as you", "Переслать в Telegram от вашего имени"),
				Args:       []connectors.Arg{chat, {Name: "id", Summary: "the message id; give id or ids"}, {Name: "ids", Summary: "several message ids separated by commas, at most 100"}, {Name: "to", Required: true, Summary: "the chat to forward to, as chat"}, {Name: "copy", Summary: "true: without \"forwarded from\""}},
				Recipients: []string{"chat", "to"}},
			{Name: "react", Summary: "put an emoji reaction on a message, or take it back (emoji=none)",
				Title:      connectors.T("React in Telegram as you", "Поставить реакцию в Telegram"),
				Args:       []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}, {Name: "emoji", Required: true, Summary: "one emoji, or none to take the reaction back"}},
				Recipients: []string{"chat"}},
			{Name: "pin-chat", Summary: "append a chat to folder pins by exact folder ID or unique pinned anchor. Both must match when given together",
				Title: connectors.T("Pin a chat in a Telegram folder", "Закрепить чат в папке Telegram"),
				Args:  []connectors.Arg{{Name: "chat", Required: true, Summary: "numeric chat ID from chats"}, {Name: "folder", Summary: "exact numeric folder ID from folders"}, anchor}},
			{Name: "pin", Summary: "pin a message",
				Title:      connectors.T("Pin a message in Telegram", "Закрепить сообщение в Telegram"),
				Args:       []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}, {Name: "silent", Summary: "true (default): without a notice to the chat"}, {Name: "only_me", Summary: "true: in a private chat, only for the person"}},
				Recipients: []string{"chat"}},
			{Name: "unpin", Summary: "unpin a message, or all of them (all=true)",
				Title:      connectors.T("Unpin in Telegram", "Открепить в Telegram"),
				Args:       []connectors.Arg{chat, {Name: "id", Summary: "the message id; not with all"}, {Name: "all", Summary: "true: unpin every message of the chat"}},
				Recipients: []string{"chat"}},
			{Name: "read", Summary: "mark a chat as read",
				Title:      connectors.T("Mark a Telegram chat as read", "Отметить чат в Telegram прочитанным"),
				Args:       []connectors.Arg{chat, {Name: "max_id", Summary: "read up to this message id; the whole chat by default"}},
				Recipients: []string{"chat"}},
			{Name: "vote", Summary: "vote in a poll (options=1,3 as the poll read numbers them) or take the vote back (options=none)",
				Title:      connectors.T("Vote in a Telegram poll as you", "Проголосовать в опросе Telegram от вашего имени"),
				Args:       []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}, {Name: "options", Required: true, Summary: "option numbers from 1, separated by commas, or none"}},
				Recipients: []string{"chat"}},
			{Name: "stop-poll", Summary: "close the person's own poll",
				Title:      connectors.T("Close your Telegram poll", "Закрыть ваш опрос в Telegram"),
				Args:       []connectors.Arg{chat, {Name: "id", Required: true, Summary: "the message id"}},
				Recipients: []string{"chat"}},
			{Name: "create", Summary: "create a group, supergroup or channel",
				Title: connectors.T("Create a chat in Telegram", "Создать чат в Telegram"),
				Args:  []connectors.Arg{{Name: "title", Required: true, Summary: "the name, at most 128 characters"}, {Name: "kind", Summary: "group (default), supergroup or channel"}, {Name: "members", Summary: "@usernames, +phones or ids separated by commas; a group needs at least one"}, {Name: "about", Summary: "the description, at most 255 characters"}}},
			{Name: "invite", Summary: "add people to a group or channel",
				Title: connectors.T("Invite to a Telegram chat", "Пригласить в чат Telegram"),
				Args:  []connectors.Arg{chat, {Name: "users", Required: true, Summary: "@usernames, +phones or ids separated by commas, at most 100"}}},
			{Name: "kick", Summary: "remove a person from a group or channel",
				Title: connectors.T("Remove from a Telegram chat", "Исключить из чата Telegram"),
				Args:  []connectors.Arg{chat, {Name: "user", Required: true, Summary: "@username, +phone or id"}, {Name: "ban", Summary: "true: keep them out (a channel or supergroup); by default they may come back"}}},
			{Name: "rename", Summary: "rename a group or channel",
				Title: connectors.T("Rename a Telegram chat", "Переименовать чат Telegram"),
				Args:  []connectors.Arg{chat, {Name: "title", Required: true, Summary: "the new name, at most 128 characters"}}},
			{Name: "describe", Summary: "change the description of a group or channel",
				Title: connectors.T("Change a Telegram chat's description", "Изменить описание чата Telegram"),
				Args:  []connectors.Arg{chat, {Name: "about", Required: true, Summary: "the new description, at most 255 characters; empty clears it"}}},
			{Name: "archive", Summary: "move a chat to the archive",
				Title: connectors.T("Archive a Telegram chat", "Архивировать чат Telegram"),
				Args:  []connectors.Arg{chat}},
			{Name: "unarchive", Summary: "move a chat out of the archive",
				Title: connectors.T("Unarchive a Telegram chat", "Вернуть чат Telegram из архива"),
				Args:  []connectors.Arg{chat}},
			{Name: "mute", Summary: "mute a chat's notifications, forever or for a while",
				Title: connectors.T("Mute a Telegram chat", "Отключить уведомления чата Telegram"),
				Args:  []connectors.Arg{chat, {Name: "for", Summary: "how long: 90m, 8h, 7d; forever by default"}}},
			{Name: "unmute", Summary: "turn a chat's notifications back on",
				Title: connectors.T("Unmute a Telegram chat", "Включить уведомления чата Telegram"),
				Args:  []connectors.Arg{chat}},
			{Name: "block", Summary: "block a person or a bot",
				Title: connectors.T("Block in Telegram", "Заблокировать в Telegram"),
				Args:  []connectors.Arg{chat}},
			{Name: "unblock", Summary: "unblock a person or a bot",
				Title: connectors.T("Unblock in Telegram", "Разблокировать в Telegram"),
				Args:  []connectors.Arg{chat}},
			{Name: "join", Summary: "join a public chat by @username or t.me link, or a private one by its invite link",
				Title: connectors.T("Join a Telegram chat", "Вступить в чат Telegram"),
				Args:  []connectors.Arg{{Name: "chat", Required: true, Summary: "@username, t.me/name or an invite link t.me/+…"}}},
			{Name: "leave", Summary: "leave a group or channel",
				Title: connectors.T("Leave a Telegram chat", "Выйти из чата Telegram"),
				Args:  []connectors.Arg{chat}},
			{Name: "note", Direct: true, Summary: "write, or send a photo or a file, to the person's own Saved Messages, at once and without a card",
				Title: connectors.T("Write to my Saved Messages", "Написать мне в «Избранное»"),
				Args: []connectors.Arg{{Name: "text", Summary: "the note, or the caption of the file; required without a file"}, format,
					file, as}},
		},
		Inbox: "telegram",
	}
}

// ---- the connection's record -----------------------------------------------------------------------------------

type memo struct {
	// Signed says the session file holds a signed-in account.
	Signed bool   `json:"signed,omitempty"`
	Self   int64  `json:"self,omitempty"`
	Who    string `json:"who,omitempty"`
	// Notes are the times of the last notes to Saved Messages, for the hourly limit.
	Notes []time.Time `json:"notes,omitempty"`
}

var (
	locksMu sync.Mutex
	locks   = map[string]*sync.Mutex{}
)

// lock serializes the record and the peer book of one connection.
func lock(id string) func() {
	locksMu.Lock()
	m := locks[id]
	if m == nil {
		m = &sync.Mutex{}
		locks[id] = m
	}
	locksMu.Unlock()
	m.Lock()
	return m.Unlock
}

func load(in connectors.Instance) memo {
	var m memo
	if in.Load != nil {
		_ = in.Load(&m)
	}
	return m
}

func keep(in connectors.Instance, m memo) error {
	if in.Store == nil {
		return nil
	}
	return in.Store(m)
}

func signed(in connectors.Instance) bool {
	if in.Dir == "" {
		return false
	}
	unlock := lock(in.ID)
	defer unlock()
	root, err := os.OpenRoot(in.Dir)
	if err != nil {
		return false
	}
	defer root.Close()
	if _, err := root.Stat("session.json"); err != nil {
		return false
	}
	return load(in).Signed
}

// signOut forgets the session after Telegram refused it (ended from another device).
func signOut(in connectors.Instance) {
	unlock := lock(in.ID)
	defer unlock()
	m := load(in)
	m.Signed, m.Self, m.Who = false, 0, ""
	_ = keep(in, m)
	if root, err := os.OpenRoot(in.Dir); err == nil {
		defer root.Close()
		_ = root.Remove("session.json")
		_ = root.Remove("updates.json")
	}
}

func sessionFile(in connectors.Instance) string { return filepath.Join(in.Dir, "session.json") }
func stateFile(in connectors.Instance) string   { return filepath.Join(in.Dir, "updates.json") }

// ---- the client --------------------------------------------------------------------------------------------------

var hashRe = regexp.MustCompile(`^[0-9a-fA-F]{32}$`)

// app reads the connection's api_id and api_hash.
func app(in connectors.Instance) (int, string, error) {
	id, err := strconv.Atoi(strings.TrimSpace(in.Config["apiId"]))
	if err != nil || id <= 0 {
		return 0, "", connectors.Sayf("api_id is a number from my.telegram.org")
	}
	hash := ""
	if in.Secret != nil {
		hash, _ = in.Secret("apiHash")
	}
	hash = strings.TrimSpace(hash)
	if !hashRe.MatchString(hash) {
		return 0, "", connectors.Sayf("api_hash is 32 hex characters from my.telegram.org")
	}
	return id, hash, nil
}

// newClient is a client of the connection's app; opts names the session and the handler of updates.
var newClient = func(in connectors.Instance, opts telegram.Options) (*telegram.Client, error) {
	id, hash, err := app(in)
	if err != nil {
		return nil, err
	}
	opts.Device = telegram.DeviceConfig{DeviceModel: "harnessly", SystemVersion: "harnessly", AppVersion: "1"}
	return telegram.NewClient(id, hash, opts), nil
}

var (
	livesMu sync.Mutex
	// lives are the clients of the running sources, by connection: reads and actions go through them.
	lives = map[string]*tg.Client{}
)

// withAPI runs f with a signed-in client of the connection: its source's, or one made for this call from a copy of
// the session (so that two clients never write the same file).
func withAPI(ctx context.Context, in connectors.Instance, f func(ctx context.Context, api *tg.Client) error) error {
	livesMu.Lock()
	api := lives[in.ID]
	livesMu.Unlock()
	if api != nil {
		return said(f(ctx, api))
	}
	if !signed(in) {
		return errNotSigned
	}
	raw, err := os.ReadFile(sessionFile(in))
	if err != nil {
		return errNotSigned
	}
	mem := &session.StorageMemory{}
	if err := mem.StoreSession(ctx, raw); err != nil {
		return err
	}
	c, err := newClient(in, telegram.Options{SessionStorage: mem, NoUpdates: true})
	if err != nil {
		return err
	}
	return said(c.Run(ctx, func(ctx context.Context) error { return f(ctx, c.API()) }))
}

var errNotSigned = connectors.Sayf("Not signed in to Telegram yet: scan the QR code in Settings → Connections")

// revoked says Telegram no longer knows the session.
func revoked(err error) bool {
	return tgerr.Is(err, "AUTH_KEY_UNREGISTERED", "SESSION_REVOKED", "SESSION_EXPIRED", "USER_DEACTIVATED",
		"USER_DEACTIVATED_BAN", "AUTH_KEY_INVALID")
}

// said turns Telegram's errors into words for the person and the agent.
func said(err error) error {
	if err == nil {
		return nil
	}
	var s *connectors.Said
	if errors.As(err, &s) || errors.Is(err, connectors.ErrNotFound) || errors.Is(err, connectors.ErrBadArgs) {
		return err
	}
	if d, ok := tgerr.AsFloodWait(err); ok {
		return connectors.Sayf("Telegram asks to wait %s before the next request", d.Round(time.Second))
	}
	if revoked(err) {
		return connectors.Sayf("Telegram ended this session: scan the QR code in Settings → Connections again")
	}
	if rpc, ok := tgerr.As(err); ok {
		return connectors.Sayf("Telegram refused: %s", rpc.Type)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return connectors.Sayf("Telegram did not answer in time")
	}
	return connectors.Sayf("Telegram: %v", err)
}

// ---- connect -----------------------------------------------------------------------------------------------------

// Check makes sure Telegram takes the app (it gives a sign-in code to it), and says whom the session signs in as, once
// it does.
func (accountConn) Check(ctx context.Context, in connectors.Instance) (connectors.Account, error) {
	if _, _, err := app(in); err != nil {
		return connectors.Account{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if signed(in) {
		var label string
		err := withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
			users, err := api.UsersGetUsers(ctx, []tg.InputUserClass{&tg.InputUserSelf{}})
			if err != nil {
				return err
			}
			if len(users) > 0 {
				if u, ok := users[0].(*tg.User); ok {
					label = userName(u)
				}
			}
			return nil
		})
		if err != nil {
			return connectors.Account{}, err
		}
		return connectors.Account{Label: label}, nil
	}
	c, err := newClient(in, telegram.Options{SessionStorage: &session.StorageMemory{}, NoUpdates: true})
	if err != nil {
		return connectors.Account{}, err
	}
	err = c.Run(ctx, func(ctx context.Context) error {
		_, err := c.QR().Export(ctx)
		return err
	})
	if tgerr.Is(err, "API_ID_INVALID", "API_ID_PUBLISHED_FLOOD") {
		return connectors.Account{}, connectors.Sayf("Telegram does not take this api_id and api_hash: copy them from my.telegram.org again")
	}
	if err != nil {
		return connectors.Account{}, said(err)
	}
	return connectors.Account{Label: "Telegram"}, nil
}

// login is the sign-in of one connection by a QR code, while the page shows it.
type login struct {
	mu      sync.Mutex
	image   string
	problem string
	failed  time.Time
	touched time.Time
	running bool
}

var (
	loginsMu sync.Mutex
	logins   = map[string]*login{}
)

// Next shows the QR code to scan while the connection is not signed in; asking it keeps the sign-in going.
func (accountConn) Next(_ context.Context, in connectors.Instance) (connectors.Step, bool) {
	if in.Dir == "" || signed(in) {
		return connectors.Step{}, false
	}
	loginsMu.Lock()
	l := logins[in.ID]
	if l == nil {
		l = &login{}
		logins[in.ID] = l
	}
	loginsMu.Unlock()

	l.mu.Lock()
	defer l.mu.Unlock()
	l.touched = time.Now()
	if !l.running && (l.problem == "" || time.Since(l.failed) > retryAfter) {
		l.running, l.problem, l.image = true, "", ""
		go signIn(in, l)
	}
	switch {
	case l.problem != "":
		return connectors.Step{Text: connectors.T(l.problem, l.problem)}, true
	case l.image == "":
		return connectors.Step{Text: connectors.T("Making the code to sign in…", "Готовлю код для входа…")}, true
	}
	return connectors.Step{
		Text: connectors.T("Scan the code from Telegram on your phone, not with the camera: Settings → Devices → "+
			"Link Desktop Device. The code changes every half a minute.",
			"Отсканируйте код из самого Telegram на телефоне, не камерой: Настройки → Устройства → "+
				"Подключить устройство. Код меняется каждые полминуты."),
		Image: l.image,
	}, true
}

// Waits says the account is not signed in yet, without making a code. Without the record (the hub has not handed the
// connection to this machine) only the lack of a session file is certain.
func (accountConn) Waits(in connectors.Instance) (connectors.Text, bool) {
	text := connectors.T("Not signed in yet: the person opens Settings → Connections → Telegram account and scans the QR code from Telegram on their phone",
		"Вход ещё не выполнен: откройте Настройки → Подключения → Telegram-аккаунт и отсканируйте QR-код из Telegram на телефоне")
	if in.Dir == "" {
		return connectors.Text{}, false
	}
	if in.Load == nil {
		_, err := os.Stat(sessionFile(in))
		return text, errors.Is(err, os.ErrNotExist)
	}
	return text, !signed(in)
}

var errNoPassword = errors.New("no cloud password")

// signIn runs the QR sign-in until it is done, it fails, or the page stops asking for the code.
func signIn(in connectors.Instance, l *login) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				l.mu.Lock()
				idle := time.Since(l.touched) > loginIdle
				l.mu.Unlock()
				if idle {
					cancel()
					return
				}
			}
		}
	}()
	err := qrSignIn(ctx, in, func(image string) {
		l.mu.Lock()
		l.image = image
		l.mu.Unlock()
	})
	l.mu.Lock()
	l.running = false
	if err != nil && ctx.Err() == nil {
		l.problem, l.failed = problemOf(err), time.Now()
	}
	l.mu.Unlock()
	if err == nil {
		loginsMu.Lock()
		delete(logins, in.ID)
		loginsMu.Unlock()
		if f := recheck.Load(); f != nil {
			(*f)(in.ID)
		}
	}
}

func problemOf(err error) string {
	switch {
	case errors.Is(err, errNoPassword):
		return "The account has a cloud password: remove this connection and connect again with the password filled in"
	case tgerr.Is(err, "PASSWORD_HASH_INVALID"):
		return "The cloud password did not fit: remove this connection and connect again with the right one"
	}
	return said(err).Error()
}

func qrSignIn(ctx context.Context, in connectors.Instance, show func(image string)) error {
	if err := os.MkdirAll(in.Dir, 0o700); err != nil {
		return err
	}
	d := tg.NewUpdateDispatcher()
	loggedIn := qrlogin.OnLoginToken(d)
	c, err := newClient(in, telegram.Options{SessionStorage: &session.FileStorage{Path: sessionFile(in)}, UpdateHandler: d})
	if err != nil {
		return err
	}
	id, hash, _ := app(in)
	return c.Run(ctx, func(ctx context.Context) error {
		q := qrlogin.NewQR(c.API(), id, hash, qrlogin.Options{Migrate: c.MigrateTo,
			Password: func(context.Context) (string, error) {
				p := ""
				if in.Secret != nil {
					p, _ = in.Secret("password")
				}
				if p == "" {
					return "", errNoPassword
				}
				return p, nil
			}})
		a, err := q.Auth(ctx, loggedIn, func(_ context.Context, t qrlogin.Token) error {
			image, err := qrImage(t)
			if err != nil {
				return err
			}
			show(image)
			return nil
		})
		if err != nil {
			return err
		}
		u, _ := a.User.(*tg.User)
		unlock := lock(in.ID)
		defer unlock()
		m := load(in)
		m.Signed = true
		if u != nil {
			m.Self, m.Who = u.ID, userName(u)
		}
		return keep(in, m)
	})
}

// qrImage is the code as a PNG data URL.
func qrImage(t qrlogin.Token) (string, error) {
	img, err := t.Image(qr.M)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}

// Forget signs this device out of Telegram when the connection is removed.
func (accountConn) Forget(ctx context.Context, in connectors.Instance) {
	defer func() {
		forgetBook(in.ID)
		loginsMu.Lock()
		delete(logins, in.ID)
		loginsMu.Unlock()
	}()
	if !signed(in) {
		return
	}
	_ = withAPI(ctx, in, func(ctx context.Context, api *tg.Client) error {
		_, err := api.AuthLogOut(ctx)
		return err
	})
}

// CanAct refuses an action before the account is signed in.
func (accountConn) CanAct(in connectors.Instance, _ string) error {
	if !signed(in) {
		return errNotSigned
	}
	return nil
}

// ---- the source --------------------------------------------------------------------------------------------------

// Watch waits for the sign-in, then follows the account's updates until ctx ends. A session ended from another device
// is forgotten, and the page shows a new code.
func (accountConn) Watch(ctx context.Context, in connectors.Instance, _ connectors.Cursor, emit connectors.Emit) error {
	for {
		for !signed(in) {
			if !sleep(ctx, pause) {
				return nil
			}
		}
		err := follow(ctx, in, emit)
		if ctx.Err() != nil {
			return nil
		}
		if revoked(err) {
			signOut(in)
			continue
		}
		return said(err)
	}
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func follow(ctx context.Context, in connectors.Instance, emit connectors.Emit) error {
	mode := in.Config["events"]
	if mode == "" {
		mode = eventsDirect
	}
	var emitMu sync.Mutex
	var self atomic.Int64
	var live atomic.Pointer[tg.Client]
	d := tg.NewUpdateDispatcher()
	src := &source{b: bookOf(in), mode: mode, self: &self, api: &apiOf{}}
	src.emit = func(ev connectors.Event) error {
		emitMu.Lock()
		defer emitMu.Unlock()
		return emit([]connectors.Event{ev}, cursorNow())
	}
	// What the message carries besides its text is read before the event goes: a voice becomes its
	// speech, a photo its description and text, a document its text, a link its page; the event gets the fact
	// «content», the signals found in that text, and the text itself. It waits in its own goroutine, so the updates go
	// on; a failure sends the event without content.
	src.attach = func(m *tg.Message, ev connectors.Event, send func(connectors.Event) error) bool {
		if api := live.Load(); api != nil && engine.Load() != nil && worthReading(ev) && len(piecesOf(m)) > 0 && pending.Load() < pendingMax {
			pending.Add(1)
			go func() {
				defer pending.Add(-1)
				sendWhenRead(ctx, ev, readWait, func(e *connectors.Event) { src.b.enrich(ctx, api, markedPeer(m.PeerID), m, e) }, send)
			}()
			return true
		}
		return false
	}
	src.register(&d)
	mgr := newManager(d, stateFile(in))
	c, err := newClient(in, telegram.Options{SessionStorage: &session.FileStorage{Path: sessionFile(in)}, UpdateHandler: mgr})
	if err != nil {
		return err
	}
	return c.Run(ctx, func(ctx context.Context) error {
		me, err := c.Self(ctx)
		if err != nil {
			return err
		}
		self.Store(me.ID)
		live.Store(c.API())
		defer live.Store(nil)
		src.b.setOwnName(me.FirstName)
		src.api.p.Store(c.API())
		defer src.api.p.Store(nil)
		// The dialogs say which groups the person mutes and reads; they are read again now and then.
		api := c.API()
		go func() {
			t := time.NewTicker(dialogsEvery)
			defer t.Stop()
			for {
				_, _ = dialogs(ctx, api, bookOf(in), dialogsKept)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
		livesMu.Lock()
		lives[in.ID] = c.API()
		livesMu.Unlock()
		defer func() {
			livesMu.Lock()
			delete(lives, in.ID)
			livesMu.Unlock()
		}()
		return mgr.Run(ctx, c.API(), me.ID, managerAuth())
	})
}

const (
	// dialogsEvery is how often the dialogs are read again for how the person keeps each chat; dialogsKept how many.
	dialogsEvery = 20 * time.Minute
	dialogsKept  = 300
)

// eventOf makes the event of a new message, or false when the connection's choice leaves it out. The person's own
// messages go everywhere (a private chat, a bot, a group, a supergroup, Saved Messages) whatever the choice, but "none";
// others' go by the choice. A channel's post and a comment under it are not messages to the person.
func eventOf(b *book, mode string, self int64, m *tg.Message) (connectors.Event, bool) {
	if mode == eventsNone {
		return connectors.Event{}, false
	}
	chat := markedPeer(m.PeerID)
	if chat == 0 {
		return connectors.Event{}, false
	}
	p, _ := b.get(chat)
	facts := map[string]string{}
	switch {
	case p.Kind == kindChannel && !p.Group:
		// A channel's post is news, not a message to the person.
		return connectors.Event{}, false
	case isComment(p, m):
		// A comment under a channel's post, and the post's own copy in the discussion group.
		return connectors.Event{}, false
	case chat == self:
		facts["chat"] = "saved"
	case m.PeerID.TypeID() == tg.PeerUserTypeID:
		facts["chat"] = "private"
		if p.Bot {
			facts["bot"] = "true"
		}
	default:
		facts["chat"] = "group"
		if !m.Out && mode == eventsDirect && !m.Mentioned {
			return connectors.Event{}, false
		}
		// How the person keeps the group: signals for the sorting step, not a filter.
		if p.Seen {
			facts["unread"] = strconv.Itoa(p.Unread)
			if p.Muted {
				facts["muted"] = "true"
			}
		}
		if p.Username != "" {
			facts["public"] = "true"
		}
		if b.isBot(m) {
			facts["bot"] = "true"
		}
	}
	// Where it was said: the chat's name, which the event's Title does not reach the hub with.
	if chat != self {
		facts["chat_name"] = clip(b.name(chat), 80)
	}
	if m.Mentioned {
		facts["mentioned"] = "true"
	}
	if p.Archived {
		facts["archived"] = "true"
	}
	if m.ID > 0 {
		facts["msg"] = strconv.Itoa(m.ID)
	}
	topic, reply := replyOf(m)
	if reply != 0 {
		facts["reply"] = "true"
		// A message number is only meaningful in its own chat. A quote
		// from another chat is not an edge to the same local number.
		if h, ok := m.ReplyTo.(*tg.MessageReplyHeader); ok && reply > 0 && reply < m.ID {
			if peer, explicit := h.GetReplyToPeerID(); !explicit || markedPeer(peer) == chat {
				facts["reply_to"] = strconv.Itoa(reply)
			}
		}
	}
	if topic != 0 {
		facts["topic"] = strconv.Itoa(topic)
	}
	if kind := mediaKind(m); kind != "" {
		facts["media"] = kind
	}
	if _, ok := m.GetFwdFrom(); ok {
		facts["forwarded"] = "true"
	}
	// The first stage of Metis: the signals of the text, found here so that the text stays on the machine.
	facts[dotsignal.Fact] = dotsignal.Encode(dotsignal.Detect(m.Message))
	id := strconv.FormatInt(chat, 10)
	if m.Out && b.sentByMetis(chat, m.ID) {
		// Sent by the agent in the person's name after their yes: Metis does not take it for something new.
		facts[FactSentBy] = SentByMetis
	}
	text := connectors.ClipText(textOf(m), connectors.TextMax)
	b.rememberMsg(chat, m.ID, &seenMsg{out: m.Out, text: text, poll: pollOfMessage(m)})
	ev := connectors.Event{
		Type:   EventMessage,
		Text:   text,
		ID:     id + ":" + strconv.Itoa(m.ID),
		At:     time.Unix(int64(m.Date), 0).UTC(),
		Actor:  b.senderName(m, self),
		Thread: "tg:" + id,
		Ref:    "message chat=" + id + " id=" + strconv.Itoa(m.ID),
		Mine:   m.Out,
		Facts:  facts,
	}
	if facts["chat"] == "group" {
		ev.Title = p.Title
	}
	if topic != 0 {
		ev.Thread += ":" + strconv.Itoa(topic)
	}
	if p.Kind == kindChannel {
		// A public supergroup's link anyone opens; a private one's opens for its members.
		if p.Username != "" {
			ev.URL = "https://t.me/" + p.Username + "/" + strconv.Itoa(m.ID)
		} else {
			_, bare := unmark(chat)
			ev.URL = "https://t.me/c/" + strconv.FormatInt(bare, 10) + "/" + strconv.Itoa(m.ID)
		}
	} else if p.Kind == kindUser && p.Username != "" {
		// A private chat has no link to a message; the chat itself opens by the other side's name (a bot, a person).
		ev.URL = "https://t.me/" + p.Username
	}
	return ev, true
}
