package main

import (
	"net/http"
	"os"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/voice"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The voice slice ("voice"): dictation over /api/voice, ffmpeg to the machine's recognition service.

func voiceLog(level, msg string, kv ...any) {
	fs := make([]agent.F, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		k, _ := kv[i].(string)
		fs = append(fs, agent.F{K: k, V: kv[i+1]})
	}
	agent.Log(level, "voice: "+msg, fs...)
}

// newVoice is the machine's dictation: ffmpeg and the recognition service it is set up with, or, when it names none, the
// engine the runtime brings itself (voice_engine.go).
func newVoice(dataDir string) *voice.Server {
	srv := voice.New(voice.Config{Socket: voiceSocket(dataDir), FFmpeg: os.Getenv("RUNTIME_VOICE_FFMPEG_BIN"), Log: voiceLog, Credentials: voiceCredentials(dataDir)})
	noteVoiceDecoder(srv)
	return srv
}

// voiceOffReason is why a machine without dictation has none: no ffmpeg, or no recognition engine to talk to.
func voiceOffReason(s *voice.Server) string {
	if !s.Decodes() {
		return wire.VoiceOffFFmpeg
	}
	return wire.VoiceOffEngine
}

func voiceRoutes(d deps) []gate.Route {
	dictation := newVoice(d.DataDir)
	return append([]gate.Route{
		{
			Slice: "voice",
			Match: func(r *http.Request) bool { return pathIs(r, "/api/voice") && isUpgrade(r) },
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !d.SessionOK(r) {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				dictation.ServeHTTP(w, r)
			}),
		},
	}, append(voiceEngineRoutes(d, dictation), voiceKeysRoutes(d, dictation)...)...)
}
