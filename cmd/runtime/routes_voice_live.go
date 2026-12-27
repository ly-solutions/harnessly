package main

import (
	"context"
	"fmt"

	"github.com/ly-solutions/harnessly/internal/journal"
	"github.com/ly-solutions/harnessly/internal/memsync"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/assistant"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/providers"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/voice/consent"
	"github.com/ly-solutions/harnessly/internal/voice/realtime"
)

// The voice mode (internal/voice/realtime): a spoken conversation in real time. The subscription route is
// unofficial and off until the person turns it on in Settings → ChatGPT; it is made with this machine's Codex sign-in.
// A person can also select a key for OpenAI Realtime or Gemini Live. Gemini always requires an explicit choice.
// Like the ChatGPT integration, only the person's own page gets in, never an agent's cli-token.
//
//	GET    <platform>/voice/live                     state
//	PUT    <platform>/voice/live/settings            {provider, subscription, voice, model}
//	POST   <platform>/voice/live/calls               {provider, sdp, relay, mode, voice, model, context} -> {id, sdp, route, model, relay}
//	GET    <platform>/voice/live/calls/<id>/events   text/event-stream
//	POST   <platform>/voice/live/calls/<id>/say      {text, task?, speak?}
//	DELETE <platform>/voice/live/calls/<id>

var (
	voiceLiveMu  sync.Mutex
	voiceLiveFor = map[string]*realtime.Service{}
)

func voiceLiveService(d deps) *realtime.Service {
	voiceLiveMu.Lock()
	defer voiceLiveMu.Unlock()
	if s := voiceLiveFor[d.DataDir]; s != nil {
		return s
	}
	s := realtime.New(realtime.Config{
		Dir:       filepath.Join(d.DataDir, "voice-live"),
		Tokens:    codexTokens(d.Home),
		Key:       liveVoiceKey(d.DataDir, providers.SpeechOpenAI),
		GeminiKey: liveVoiceKey(d.DataDir, providers.SpeechGemini),
		Endpoints: voiceLiveEndpoints(os.Getenv),
		Handoff:   voiceHandoff,
		Notes:     voiceNotes(d),
		History:   voiceHistory(d),
		Primed:    voicePrimed,
		Relayed:   voiceRelayed,
		Live:      voiceLiveFlag(d),
		// The subscription route's model is the newest «gpt-live» the machine's Codex knows.
		LiveModels: func() []string { return codexLiveModels(d) },
		// The team's deployment turns the subscription route on for everyone who never turned it (15.11, the owner's
		// decision); any other installation keeps it off until its person turns it.
		SubscriptionOn: os.Getenv("RUNTIME_VOICE_SUBSCRIPTION") == "on",
	})
	voiceLiveFor[d.DataDir] = s
	return s
}

// codexTokens reads the machine's Codex sign-in each time it is asked: Codex refreshes it itself, nothing rotates here.
func codexTokens(home string) realtime.TokenSource {
	return realtime.TokenFunc(func() (realtime.Token, bool) {
		l := limits.ReadCodexLogin(limits.CodexHome(os.Getenv("CODEX_HOME"), home))
		if l == nil {
			return realtime.Token{}, false
		}
		return realtime.Token{Access: l.AccessToken, Account: l.AccountID}, true
	})
}

// Read on every call so removal and replacement apply immediately.
func liveVoiceKey(dataDir, provider string) realtime.KeyFunc {
	return func() (string, bool) {
		k, err := voiceStore(dataDir).Key(provider)
		return k, err == nil && k != ""
	}
}

// voiceLiveEndpoints are the vendors' own, or a test's fake on this machine (RUNTIME_VOICE_CALL_URL and
// RUNTIME_VOICE_LIVE_URL, loopback only: a token never goes to another host).
func voiceLiveEndpoints(getenv func(string) string) realtime.Endpoints {
	call, live := strings.TrimSpace(getenv("RUNTIME_VOICE_CALL_URL")), strings.TrimSpace(getenv("RUNTIME_VOICE_LIVE_URL"))
	if call == "" && live == "" {
		return realtime.DefaultEndpoints()
	}
	ep := realtime.DefaultEndpoints()
	if !chatgptEndpointOK(call) || !chatgptEndpointOK(strings.Replace(strings.Replace(live, "ws://", "http://", 1), "wss://", "https://", 1)) {
		agent.Log("warn", "voice: RUNTIME_VOICE_CALL_URL and RUNTIME_VOICE_LIVE_URL must both be loopback addresses; OpenAI's own are used")
		return realtime.DefaultEndpoints()
	}
	ep.Call, ep.Live = call, live
	return ep
}

func voiceLiveRoutes(d deps) []gate.Route {
	guard := func(w http.ResponseWriter, r *http.Request) bool {
		if sameorigin.Refuse(w, r) {
			return false
		}
		if !d.SessionOK(r) {
			secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
			return false
		}
		return true
	}
	var routes []gate.Route
	for _, base := range []string{platformAPI + "/voice/live", "/agents" + platformAPI + "/voice/live"} {
		var h http.Handler
		var once sync.Once
		routes = append(routes, gate.Route{
			Match: func(r *http.Request) bool { return r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/") },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				once.Do(func() { h = voiceLiveService(d).Handler(base, guard) })
				h.ServeHTTP(w, r)
			}),
		})
	}
	return routes
}

// voiceHandoff writes each task the voice handed over, and each result told back for it, into the journal
// (voice.handoff): a voice that promised work nobody started shows as a call without these lines.
// The words themselves stay out of the journal: what a person said is theirs, its length shows the handoff happened.
func voiceHandoff(step, mode, task, text string) {
	journal.Add(journal.Entry{At: time.Now().UnixMilli(), Level: journal.Info, Source: journal.SourceRuntime,
		Event: "voice.handoff", Tool: mode + "/" + step, Trace: task, Text: strconv.Itoa(len([]rune(text))) + " chars"})
}

// voiceNotes are the person's agents' notes about them (user profile, pinned facts, and feedback rules). When opened
// from an agent chat, that chat's project memory and autoMemoryDirectory are read; for the assistant, ChatGPT chats, or
// calls without a project cwd, memories are aggregated across autoMemoryDirectory and all project memory folders.
func voiceNotes(d deps) func(conv string) []string {
	claudeDir := env("CLAUDE_CONFIG_DIR", filepath.Join(d.Home, ".claude"))
	return func(conv string) []string {
		var dirs []string
		if autoDir := memsync.AutoMemoryDir(claudeDir, d.Home); autoDir != "" {
			dirs = append(dirs, autoDir)
		}
		if conv != "" && !strings.HasPrefix(conv, "assistant:") && !strings.HasPrefix(conv, "gpt:") && d.ChatWork != nil {
			if cw := d.ChatWork(); cw != nil {
				if cwd, ok := cw.chatCwd(conv); ok && cwd != "" {
					dirs = append(dirs, memsync.ResolveMemoryDir(claudeDir, d.Home, cwd))
					return realtime.MemoryNotesAll(dirs...)
				}
			}
		}
		if projDirs, err := filepath.Glob(filepath.Join(claudeDir, "projects", "*", "memory")); err == nil {
			dirs = append(dirs, projDirs...)
		}
		return realtime.MemoryNotesAll(dirs...)
	}
}

// voiceHistory loads recent turns from the ongoing talk so a new call continues naturally instead of starting blank:
// assistant mode reads talk.json; ChatGPT mode reads the ChatGPT chat's messages.
func voiceHistory(d deps) func(mode, conv string) []realtime.HistoryLine {
	return func(mode, conv string) []realtime.HistoryLine {
		switch {
		case mode == realtime.ModeAssistant || conv == "assistant:":
			talk := assistantService(d).Get("")
			var out []realtime.HistoryLine
			for _, l := range talk.Lines {
				if (l.Role == assistant.RoleUser || l.Role == assistant.RoleAssistant) && strings.TrimSpace(l.Text) != "" {
					out = append(out, realtime.HistoryLine{Role: l.Role, Text: l.Text})
				}
			}
			if len(out) > 24 {
				out = out[len(out)-24:]
			}
			return out
		case strings.HasPrefix(conv, "gpt:"):
			id := strings.TrimPrefix(conv, "gpt:")
			chat, ok, err := chatgptService(d).Chat(id)
			if err != nil || !ok {
				return nil
			}
			var out []realtime.HistoryLine
			for _, m := range chat.Messages {
				if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Text) != "" {
					out = append(out, realtime.HistoryLine{Role: m.Role, Text: m.Text})
				}
			}
			if len(out) > 24 {
				out = out[len(out)-24:]
			}
			return out
		default:
			return nil
		}
	}
}

// voicePrimed journals how much a call started knowing (voice.primer): the sizes, never the words.
func voicePrimed(route string, sizes map[string]int) {
	journal.Add(journal.Entry{At: time.Now().UnixMilli(), Level: journal.Info, Source: journal.SourceRuntime,
		Event: "voice.primer", Tool: route, Text: fmt.Sprintf("about %d chars, notes %d, history %d, screen %d chars",
			sizes["about"], sizes["notes"], sizes["history"], sizes["screen"])})
}

// voiceRelayed journals how the machine's connection of a call over the machine goes (voice.relay), in the scope of
// the call's start: with the chat's id the chat's agent sees the lines, as it sees the page's voice.connect-timeout.
func voiceRelayed(ctx context.Context, level, text string) {
	l := journal.Info
	if level == "warn" {
		l = journal.Warn
	}
	journal.Add(journal.Fill(ctx, journal.Entry{At: time.Now().UnixMilli(), Level: l, Source: journal.SourceRuntime,
		Event: "voice.relay", Text: text}))
}

// voiceLiveFlag marks the chat a call is opened from while it lasts: a file named by the agent's tmux session under
// <data>/voice-live/live, which the agent's PreToolUse hook (`harnessly hook voice-guard`) looks for to ask the person
// before a call that reaches outside (internal/voice/consent).
func voiceLiveFlag(d deps) func(conv string, on bool) {
	dir := filepath.Join(d.DataDir, consent.LiveDir)
	return func(conv string, on bool) {
		if d.ChatWork == nil {
			return
		}
		cw := d.ChatWork()
		if cw == nil {
			return
		}
		session, ok := cw.chatSession(conv)
		if !ok {
			return
		}
		if err := consent.Mark(dir, session, on); err != nil {
			agent.Log("warn", "voice: the live mark of a chat: "+err.Error())
		}
	}
}
