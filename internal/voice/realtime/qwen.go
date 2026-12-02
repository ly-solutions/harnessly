package realtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ly-solutions/harnessly/internal/voice/pcm"
)

const (
	qwenInputLimit = 5 * 60 * 16000 * 2
	qwenReplyLimit = 10 * 60 * 24000 * 2
)

// QwenAudioTurn sends one recording over the configured connection and returns the spoken
// reply as a 24 kHz WAV with its transcript. The caller authorizes the input file.
func QwenAudioTurn(ctx context.Context, base, key, model, inputAudio string) ([]byte, string, error) {
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil, "", errors.New("Qwen realtime requires a configured HTTPS provider base")
	}
	endpoint = endpoint.JoinPath("api-ws/v1/realtime")
	endpoint.Scheme = "wss"
	endpoint.RawQuery = url.Values{"model": {model}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	samples, err := qwenInput(ctx, inputAudio)
	if err != nil {
		return nil, "", err
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return qwenExchange(ctx, client, endpoint.String(), key, samples)
}

// Decode the authorized recording over a pipe. Bound the decoded duration even for highly
// compressed input and disable nested file or network reads by ffmpeg.
func qwenInput(ctx context.Context, path string) ([]byte, error) {
	input, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	bin := os.Getenv("RUNTIME_VOICE_FFMPEG_BIN")
	if bin == "" {
		bin = "ffmpeg"
	} else if !filepath.IsAbs(bin) {
		return nil, errors.New("RUNTIME_VOICE_FFMPEG_BIN must be absolute")
	}
	cmd := exec.CommandContext(ctx, bin, "-nostdin", "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	cmd.Stdin = input
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ffmpeg to decode the recording: %w", err)
	}
	samples, err := io.ReadAll(io.LimitReader(out, qwenInputLimit+1))
	if len(samples) > qwenInputLimit || err != nil {
		cancel()
	}
	wait := cmd.Wait()
	if len(samples) > qwenInputLimit {
		return nil, errors.New("realtime input exceeds five minutes")
	}
	if err != nil {
		return nil, err
	}
	if wait != nil || len(samples) == 0 {
		return nil, errors.New("ffmpeg could not decode the recording")
	}
	return samples, nil
}

type qwenEvent struct {
	Type       string
	Delta      string
	Transcript string
	Response   struct{ Status string }
}

func qwenExchange(ctx context.Context, client *http.Client, endpoint, key string, samples []byte) ([]byte, string, error) {
	conn, resp, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: client, HTTPHeader: http.Header{"Authorization": {"Bearer " + key}}})
	if err != nil {
		if resp != nil {
			return nil, "", fmt.Errorf("Qwen realtime handshake returned HTTP %d", resp.StatusCode)
		}
		return nil, "", errors.New("could not connect to Qwen realtime")
	}
	defer conn.CloseNow()
	conn.SetReadLimit(4 << 20)
	write := func(v any) error { return wsjson.Write(ctx, conn, v) }
	update := map[string]any{"type": "session.update", "session": map[string]any{"modalities": []string{"text", "audio"}, "turn_detection": nil}}
	if err := write(update); err != nil {
		return nil, "", err
	}
	var raw bytes.Buffer
	var partial strings.Builder
	var transcript []string
	var textBytes int
	uploaded := false
	for {
		var event qwenEvent
		if err := wsjson.Read(ctx, conn, &event); err != nil {
			if ctx.Err() != nil {
				return nil, "", ctx.Err()
			}
			return nil, "", errors.New("Qwen realtime disconnected before completing the response")
		}
		switch event.Type {
		case "session.updated":
			if uploaded {
				continue
			}
			uploaded = true
			for len(samples) > 0 {
				n := min(len(samples), 3200)
				err := write(map[string]string{"type": "input_audio_buffer.append", "audio": base64.StdEncoding.EncodeToString(samples[:n])})
				if err != nil {
					return nil, "", err
				}
				samples = samples[n:]
			}
			if err := write(map[string]string{"type": "input_audio_buffer.commit"}); err != nil {
				return nil, "", err
			}
			if err := write(map[string]string{"type": "response.create"}); err != nil {
				return nil, "", err
			}
		case "response.audio.delta":
			chunk, err := base64.StdEncoding.DecodeString(event.Delta)
			if err != nil || raw.Len()+len(chunk) > qwenReplyLimit {
				return nil, "", errors.New("invalid or oversized realtime audio")
			}
			raw.Write(chunk)
		case "response.audio_transcript.delta":
			partial.WriteString(event.Delta)
		case "response.audio_transcript.done":
			line := event.Transcript
			if line == "" {
				line = partial.String()
			}
			transcript = append(transcript, line)
			textBytes += len(line)
			partial.Reset()
		case "response.done":
			if event.Response.Status != "completed" || raw.Len() == 0 || raw.Len()%2 != 0 {
				return nil, "", errors.New("realtime response ended without complete audio")
			}
			if partial.Len() > 0 {
				transcript = append(transcript, partial.String())
			}
			return pcm.WAV(raw.Bytes(), 24000), strings.Join(transcript, "\n"), nil
		case "error":
			// The upstream error may quote request content or credentials.
			return nil, "", errors.New("Qwen realtime rejected the voice request")
		}
		if textBytes+partial.Len() > 1<<20 || len(transcript) > 8192 {
			return nil, "", errors.New("oversized realtime transcript")
		}
	}
}
