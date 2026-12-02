package realtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ly-solutions/harnessly/internal/voice/pcm"
)

func TestQwenRecordingTurn(t *testing.T) {
	samples := bytes.Repeat([]byte{80, 9}, 6200)
	for _, tc := range []struct {
		name, status string
		fail         bool
	}{{"completed", "completed", false}, {"cancelled", "cancelled", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/proxy/api-ws/v1/realtime" || r.URL.Query().Get("model") != "qwen-audio-test" || r.Header.Get("Authorization") != "Bearer test-only" {
					t.Error("wrong route or credentials")
					return
				}
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				var event map[string]any
				if err := wsjson.Read(ctx, conn, &event); err != nil || event["type"] != "session.update" {
					t.Error("missing session configuration")
					return
				}
				_ = wsjson.Write(ctx, conn, map[string]string{"type": "session.updated"})
				var audio bytes.Buffer
				for {
					var ev struct{ Type, Audio string }
					if err := wsjson.Read(ctx, conn, &ev); err != nil {
						t.Error(err)
						return
					}
					if ev.Type == "input_audio_buffer.commit" {
						break
					}
					data, err := base64.StdEncoding.DecodeString(ev.Audio)
					if err != nil || ev.Type != "input_audio_buffer.append" {
						t.Error("bad input chunk")
						return
					}
					audio.Write(data)
				}
				if !bytes.Equal(audio.Bytes(), samples) {
					t.Error("audio lost")
				}
				if err := wsjson.Read(ctx, conn, &event); err != nil || event["type"] != "response.create" {
					t.Error("missing response request")
					return
				}
				for _, e := range []map[string]string{{"type": "response.audio.delta", "delta": "AQI="}, {"type": "response.audio_transcript.delta", "delta": "Hello"}, {"type": "response.audio.delta", "delta": "AwQ="}, {"type": "response.audio_transcript.done", "transcript": "Hello there"}} {
					_ = wsjson.Write(ctx, conn, e)
				}
				_ = wsjson.Write(ctx, conn, map[string]any{"type": "response.done", "response": map[string]string{"status": tc.status}})
			}))
			defer server.Close()
			wav, text, err := qwenExchange(ctx, server.Client(), "wss"+strings.TrimPrefix(server.URL, "https")+"/proxy/api-ws/v1/realtime?model=qwen-audio-test", "test-only", samples)
			if tc.fail {
				if err == nil || len(wav) > 0 {
					t.Fatal("cancelled response produced a file")
				}
				return
			}
			if err != nil || len(wav) != 48 || string(wav[:4]) != "RIFF" || binary.LittleEndian.Uint32(wav[24:]) != 24000 || !bytes.Equal(wav[44:], []byte{1, 2, 3, 4}) || text != "Hello there" {
				t.Fatalf("invalid result %d %q %v", len(wav), text, err)
			}
		})
	}
}

func TestQwenDecodeRecording(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg unavailable")
	}
	p := filepath.Join(t.TempDir(), "example.wav")
	samples := bytes.Repeat([]byte{0, 7}, 4800)
	if err := os.WriteFile(p, pcm.WAV(samples, 16000), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := qwenInput(context.Background(), p)
	if err != nil || !bytes.Equal(got, samples) {
		t.Fatalf("recording decode: %d bytes, %v", len(got), err)
	}
}
