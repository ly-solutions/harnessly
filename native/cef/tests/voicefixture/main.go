// The installed desktop journey's local replacement for a live voice provider.
// The production runtime still brokers SDP and the WebSocket control channel.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/pion/webrtc/v4"
)

type fixture struct {
	reply chan struct{}
	once  sync.Once
}

func (f *fixture) answer(w http.ResponseWriter, r *http.Request) {
	var offer struct {
		SDP string `json:"sdp"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10)).Decode(&offer); err != nil {
		http.Error(w, "Invalid SDP request", http.StatusBadRequest)
		return
	}
	log.Print("Voice fixture received an SDP offer")
	answer, err := f.connect(r.Context(), offer.SDP)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Location", "/realtime/calls/rtc_desktop_fixture")
	w.Header().Set("Content-Type", "application/sdp")
	_, _ = io.WriteString(w, answer)
}

func (f *fixture) connect(ctx context.Context, offer string) (string, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}
	keep := false
	defer func() {
		if !keep {
			_ = pc.Close()
		}
	}()
	reply, err := webrtc.NewTrackLocalStaticRTP(webrtc.RTPCodecCapability{
		MimeType: webrtc.MimeTypeOpus, ClockRate: 48_000, Channels: 2,
	}, "voice-reply", "remote")
	if err != nil {
		return "", err
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return "", err
	}
	sender, err := pc.AddTrack(reply)
	if err != nil {
		return "", err
	}
	go func() {
		rtcp := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(rtcp); err != nil {
				return
			}
		}
	}()
	pc.OnTrack(func(microphone *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			packet, _, err := microphone.ReadRTP()
			if err != nil {
				return
			}
			if err := reply.WriteRTP(packet); err != nil {
				return
			}
			f.once.Do(func() { close(f.reply) })
		}
	})
	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		if state == webrtc.PeerConnectionStateFailed || state == webrtc.PeerConnectionStateDisconnected {
			_ = pc.Close()
		}
	})
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		return "", err
	}
	select {
	case <-gathered:
		keep = true
		return pc.LocalDescription().SDP, nil
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(5 * time.Second):
		return "", errors.New("fixture ICE gathering timed out")
	}
}

func (f *fixture) control(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := conn.CloseRead(r.Context())
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"session.started","session":{"id":"fixture"}}`)); err != nil {
		return
	}
	select {
	case <-f.reply:
		log.Print("Voice fixture received microphone RTP and sent the audio reply")
		_ = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"turn.done","turn":{"role":"assistant","transcript":"Desktop audio fixture replied"}}`))
	case <-ctx.Done():
		return
	}
	<-ctx.Done()
}

func main() {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	f := &fixture{reply: make(chan struct{})}
	routes := http.NewServeMux()
	routes.HandleFunc("POST /realtime/calls", f.answer)
	routes.HandleFunc("GET /live/rtc_desktop_fixture", f.control)
	if err := os.WriteFile(os.Args[1], []byte(listener.Addr().String()), 0600); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Handler: routes, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.Serve(listener))
}
