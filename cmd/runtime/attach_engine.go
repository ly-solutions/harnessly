package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/attachread"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/voice/cloud"
)

// attachEngine reads the attachments of messages on this machine: the OpenRouter key comes from the safe
// (openrouter-key), the cache and the day's budget live in <data>/attach, apart for each owner. HARNESS_ATTACH_DAILY_USD
// sets the day's budget of one owner (default 0.5; a negative number leaves only the free means).
func attachEngine(d deps) *attachread.Engine {
	e := &attachread.Engine{
		Dir: filepath.Join(d.DataDir, "attach"),
		Key: func(ctx context.Context) (string, error) {
			values, err := safeFor(d).store.Reveal([]string{dotsignal.OpenRouterKeySecret}, secrets.Use{Title: "Разбор вложений Метиса"})
			if err != nil {
				return "", err
			}
			return values[dotsignal.OpenRouterKeySecret], nil
		},
	}
	// Speech can be read free of charge by the ChatGPT plan on the machine's Codex sign-in (the dictation's engine): after
	// Telegram's own transcription, before the paid models, which take over when it is down. It is OFF unless
	// HARNESS_ATTACH_CHATGPT=1: on the hard eval set (docs/hub/attachments.md) it hears noisy, accented and mixed-language
	// speech far worse than the paid models (59% against 95%) and saves less than a cent a day.
	if login := voiceCodexLogin(d.DataDir); login != nil && envOn("HARNESS_ATTACH_CHATGPT") {
		e.Transcribe = func(ctx context.Context, pcm []byte) (string, error) {
			token, err := login.Token(ctx)
			if err != nil {
				return "", err
			}
			text, failure := cloud.ChatGPTTranscribe(ctx, cloud.Options{Key: token, Folder: login.AccountID(), Lang: "auto"}, pcm)
			if failure != "" {
				return "", errors.New(failure)
			}
			return text, nil
		}
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(os.Getenv("HARNESS_ATTACH_DAILY_USD")), 64); err == nil && v != 0 {
		e.DailyUSD = v
	}
	return e
}

func envOn(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
