package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/voice/pcm"
)

const (
	// chatGPTURL is not a documented API: OpenAI's plan usage covers the Responses API only and says the transcription
	// API is not part of it. It can change or close at any time, so this engine is only ever the person's own pick.
	//
	// It takes a finished recording and has no stream. The open source Codex CLI has none on a plan either: its
	// transcription session (RealtimeSessionMode::Transcription) goes over the Realtime API's websocket, which it opens
	// with an API key only, and the call it makes on a plan's sign-in is a spoken conversation and refuses that mode.
	// So nothing here tries to open one; the words come while the person speaks by recognizing pieces (chatgpt_live.go).
	chatGPTURL = "https://chatgpt.com/backend-api/transcribe"
	// chatGPTClient names this client as what it is; it does not pass for one of OpenAI's own apps.
	chatGPTClient = "harnessly-voice"
	// chatGPTRate is the samples a second of the audio (mono PCM16) this engine takes.
	chatGPTRate = 16000
	// chatGPTHoldMax caps the audio held in memory until it is recognized: 30 minutes.
	chatGPTHoldMax = 30 * 60 * chatGPTRate * 2
	// chatGPTWait is how long the answer to a whole recording may take.
	chatGPTWait = 60 * time.Second
	// maxRetryAfter bounds the seconds a Retry-After is believed for: longer than any dictation.
	maxRetryAfter = 24 * 60 * 60
)

// MsgNoLogin is said where the plan's model is picked and the machine's Codex is not signed in by a plan. The page has
// words and a button of its own for it (NoticeNone); these are for a page that does not know the code.
var MsgNoLogin = locale.T("Voice input by the ChatGPT plan needs a sign-in on this machine: Settings, Agents, Codex.",
	"Для голосового ввода по подписке ChatGPT нужен вход на этой машине: «Настройки», «Агенты», Codex.")

// What a refusal says to the person. The answer's body is not repeated: nothing of it is needed.
var (
	msgPlanNoLogin = MsgNoLogin
	msgPlanTooLong = locale.T("The recording is longer than 30 minutes: the ChatGPT plan will not take it.",
		"Запись длиннее 30 минут: распознавание по подписке её не примет.")
	msgPlanNotSent = locale.T("The recording could not be sent to ChatGPT.", "Не удалось отправить запись на распознавание.")
	msgPlanLate    = locale.T("ChatGPT did not answer in time: try again.", "ChatGPT не ответил вовремя: попробуйте ещё раз.")
	msgPlanNoNet   = locale.T("ChatGPT cannot be reached: check the network.", "ChatGPT недоступен: проверьте сеть.")
	msgPlanOdd     = locale.T("ChatGPT answered in an unexpected way: this way of recognizing may have changed.",
		"ChatGPT ответил не так, как ожидалось: возможно, этот способ распознавания изменился.")
	msgPlanLogin = locale.T("ChatGPT did not accept this machine's sign-in. Sign in again: Settings, Agents, Codex.",
		"ChatGPT не принял вход этой машины. Войдите заново: «Настройки», «Агенты», Codex.")
	msgPlanLimit = locale.T("The ChatGPT plan's recognition limit is reached: try later or pick another model.",
		"Лимит распознавания по подписке исчерпан: попробуйте позже или выберите другую модель.")
	msgPlanClosed = locale.T("ChatGPT refused to recognize (%d): this way may be closed. Pick another model in Voice input.",
		"ChatGPT отказал в распознавании (%d): возможно, этот способ закрыт. Выберите другую модель в «Голосовом вводе».")
	msgPlanStatus = locale.T("ChatGPT did not recognize the recording (%d): try again.",
		"ChatGPT не распознал запись (%d): попробуйте ещё раз.")
)

// planFailure is why the plan did not recognize: a Notice code, and the message for the person.
type planFailure struct {
	code    string
	message string
	// after is how long the server asked to wait (Retry-After); 0: it did not say.
	after time.Duration
	// answered: the server got the audio and failed, so asking again costs the same upload.
	answered bool
}

// ChatGPT recognizes on the ChatGPT plan with the Codex CLI's sign-in (opts.Key is its token, opts.Folder its account).
// The way takes a finished recording: without opts.Live it gets the whole of it once the audio ends and no partial text
// comes; with it the recording goes in pieces while the person speaks (chatGPTLive). It takes no prompt, so opts.Hints
// go unused.
func ChatGPT(ctx context.Context, opts Options, pcm <-chan []byte, ev Events) {
	if opts.Key == "" {
		ev.Fail(NoticeNone, msgPlanNoLogin.String())
		return
	}
	if opts.Live {
		chatGPTLive(ctx, opts, pcm, ev)
		return
	}
	ev.Ready()
	var audio []byte
	for b := range pcm {
		if len(audio)+len(b) > chatGPTHoldMax {
			ev.Fail("", msgPlanTooLong.String())
			return
		}
		audio = append(audio, b...)
	}
	if ctx.Err() != nil {
		return
	}
	if len(audio) == 0 {
		ev.Final("")
		return
	}
	text, failure := chatGPTTranscribe(ctx, &opts, audio, chatGPTWait)
	switch {
	case ctx.Err() != nil:
	case failure != nil:
		ev.Fail(failure.code, failure.message)
	default:
		ev.Final(text)
	}
}

// chatGPTTranscribe recognizes the audio in one request. A sign-in the server refused is read again once: the Codex CLI
// may have renewed it since the dictation began; opts then keep the new one.
func chatGPTTranscribe(ctx context.Context, opts *Options, audio []byte, wait time.Duration) (string, *planFailure) {
	text, failure := chatGPTAsk(ctx, *opts, audio, wait)
	if failure == nil || failure.code != NoticeLogin || opts.Again == nil {
		return text, failure
	}
	key, folder, err := opts.Again()
	if err != nil || key == "" || key == opts.Key {
		return "", failure
	}
	opts.Key, opts.Folder = key, folder
	return chatGPTAsk(ctx, *opts, audio, wait)
}

// chatGPTAsk posts the audio and gives its text, or why there is none.
func chatGPTAsk(ctx context.Context, opts Options, audio []byte, wait time.Duration) (string, *planFailure) {
	lost := func(m locale.Text) (string, *planFailure) {
		return "", &planFailure{code: NoticeLost, message: m.String()}
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	hdr := textproto.MIMEHeader{}
	hdr.Set("Content-Disposition", `form-data; name="file"; filename="audio.wav"`)
	hdr.Set("Content-Type", "audio/wav")
	part, _ := form.CreatePart(hdr)
	_, _ = part.Write(pcm.WAV(audio, chatGPTRate))
	if opts.Lang == "ru" || opts.Lang == "en" {
		_ = form.WriteField("language", opts.Lang)
	}
	_ = form.Close()

	url := opts.Endpoint
	if url == "" {
		url = chatGPTURL
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, &body)
	if err != nil {
		return lost(msgPlanNotSent)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+opts.Key)
	req.Header.Set("User-Agent", chatGPTClient)
	if opts.Folder != "" {
		req.Header.Set("ChatGPT-Account-Id", opts.Folder)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return lost(msgPlanLate)
		}
		return lost(msgPlanNoNet)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return lost(msgPlanNoNet)
	}
	if resp.StatusCode != http.StatusOK {
		return "", chatGPTRefusal(resp)
	}
	var out struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Text == nil {
		return "", &planFailure{code: NoticeClosed, message: msgPlanOdd.String()}
	}
	return strings.TrimSpace(*out.Text), nil
}

// chatGPTRefusal is an answer other than 200 as the person should read it.
func chatGPTRefusal(resp *http.Response) *planFailure {
	status := resp.StatusCode
	switch status {
	case http.StatusUnauthorized:
		return &planFailure{code: NoticeLogin, message: msgPlanLogin.String()}
	case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return &planFailure{code: NoticeClosed, message: fmt.Sprintf(msgPlanClosed.String(), status)}
	case http.StatusTooManyRequests:
		after, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return &planFailure{code: NoticeLimit, message: msgPlanLimit.String(), after: time.Duration(min(max(after, 0), maxRetryAfter)) * time.Second}
	}
	failure := &planFailure{code: NoticeLost, message: fmt.Sprintf(msgPlanStatus.String(), status), answered: true}
	// A redirect or another refusal of the request is no outage: the same request would only be refused again.
	if status < 500 && status != http.StatusRequestTimeout && status != http.StatusTooEarly {
		failure.code = NoticeClosed
	}
	return failure
}

// ChatGPTTranscribe is the same recognition for a caller that already holds the whole recording (the attachments of
// messages): pcm is mono, 16 kHz, 16-bit little-endian; opts.Key and opts.Folder are the Codex sign-in's token
// and account. It gives the text, or the failure in the person's words; no text and no failure is a recording of silence.
func ChatGPTTranscribe(ctx context.Context, opts Options, pcm []byte) (text, failure string) {
	if opts.Key == "" {
		return "", msgPlanNoLogin.String()
	}
	if len(pcm) == 0 {
		return "", ""
	}
	if len(pcm) > chatGPTHoldMax {
		return "", msgPlanTooLong.String()
	}
	text, why := chatGPTTranscribe(ctx, &opts, pcm, chatGPTWait)
	if why != nil {
		return "", why.message
	}
	return text, ""
}
