// Package cloud holds the streaming recognizers that send the audio to a provider (OpenAI Realtime transcription,
// Yandex SpeechKit v3). They are used only when the person picked that model in Settings. Each is a function over a
// channel of PCM and a set of callbacks, so internal/voice can drive it like the machine's own recognition service.
package cloud

import "context"

// Options is what a recognition is started with.
type Options struct {
	// Lang is "ru", "en" or "auto".
	Lang string
	// Key is the provider's API key (for ChatGPT, the Codex sign-in's token); Folder is Yandex's folder id ("" when the
	// key needs none) or the ChatGPT account.
	Key    string
	Folder string
	// Hints are the person's dictionary words, passed to a provider that takes them as a prompt.
	Hints []string
	// Live says the audio comes as it is spoken and the person agreed that it is sent while they speak: an engine
	// without a stream of its own (ChatGPT) then recognizes it in pieces. Without it that engine waits for the end.
	Live bool
	// Again reads the sign-in anew after the provider refused it (the Codex CLI may have renewed it meanwhile); nil:
	// the one given is all there is.
	Again func() (key, folder string, err error)
	// Endpoint overrides the provider's address; for tests only (the runtime never takes it from a person).
	Endpoint string
}

// Events are what a recognition reports. Ready is called once, when the provider accepted the session and audio may
// flow; Partial carries the whole text so far; Final the whole text, once, after the audio ended (the last call);
// Fail ends the recognition with a message in the person's words (the last call, instead of Final) and, where the page
// can offer a way on, why (a Notice code, else ""). Notice says that the words stopped coming while the recording goes on,
// and why (a Notice code and a message in the person's words); it may be nil. Here says that the machine's own model
// recognizes the recording in place of the picked one, and why; only internal/voice calls it.
type Events struct {
	Ready   func()
	Partial func(text string)
	Final   func(text string)
	Fail    func(why, message string)
	Notice  func(code, message string)
	Here    func(why string)
}

// Why the words stopped coming while the person speaks (Events.Notice), or why there is no text (Events.Fail).
const (
	NoticeLimit  = "limit"    // the plan's limit is reached
	NoticeLogin  = "login"    // the sign-in was refused
	NoticeNone   = "no-login" // there is no sign-in on the machine
	NoticeClosed = "closed"   // the provider refuses this way of recognizing
	NoticeLost   = "lost"     // no connection to the provider, or it fails
)

// Func recognizes the PCM (mono, 16 kHz, 16-bit little-endian) that comes on pcm until it is closed, and returns when
// it called Final or Fail. A cancelled ctx stops it at once without either call.
type Func func(ctx context.Context, opts Options, pcm <-chan []byte, ev Events)
