package mediagen

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/preview"
)

// These are the non-chat protocols documented at docs.qwencloud.com/token-plan/best-practices.
// A supported model must also be offered by the selected connection.
var qwenOperations = map[string]string{
	"wan3.0-video": "video", "qwen-image-3.0-pro": "image", "wan2.7-image": "image", "wan2.7-image-pro": "image",
	"qwen-audio-3.0-tts-plus": "speech", "qwen-audio-3.0-asr-flash": "transcribe", "qwen-audio-3.0-realtime-plus": "realtime",
}

type CatalogModel struct {
	Unavailable  string `json:"unavailable,omitempty"`
	Proxied      bool   `json:"-"`
	Provider     string `json:"provider"`
	ProviderName string `json:"providerName"`
	Model        string `json:"model"`
	Label        string `json:"label"`
	Operation    string `json:"operation"`
	Billing      string `json:"billing"`
}

// qwenBase keeps the selected origin and any gateway mount. Only Qwen's documented API layouts
// identify a compatible custom gateway. An arbitrary chat endpoint does not imply a media route.
func qwenBase(p string, allowHTTP bool) (string, bool) {
	u, err := url.Parse(p)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Scheme != "https" && !(allowHTTP && u.Scheme == "http")) {
		return "", false
	}
	path := strings.TrimRight(u.Path, "/")
	for _, suffix := range []string{"/apps/anthropic", "/compatible-mode/v1", "/api/v1"} {
		if root, ok := strings.CutSuffix(path, suffix); ok {
			u.Path = root
			return u.String(), true
		}
	}
	host := strings.ToLower(u.Hostname())
	if path == "" && (strings.HasSuffix(host, ".maas.qwencloudapi.com") || host == "maas.qwencloudapi.com") {
		u.Path = ""
		return u.String(), true
	}
	return "", false
}

// Keep a Token Plan credential on its own route. A gateway can retain its path prefix while
// forwarding that plan key. The provider documents sk-sp- as the dedicated plan credential.
func qwenBilling(base, key string) string {
	u, _ := url.Parse(base)
	if u.Hostname() == "token-plan.maas.qwencloudapi.com" || strings.HasPrefix(key, "sk-sp-") {
		return "token-plan"
	}
	return "pay-as-you-go"
}

func qwenCredentialOK(base, key string) bool {
	u, _ := url.Parse(base)
	host := strings.ToLower(u.Hostname())
	if host == "maas.qwencloudapi.com" || strings.HasSuffix(host, ".maas.qwencloudapi.com") {
		return (host == "token-plan.maas.qwencloudapi.com") == strings.HasPrefix(key, "sk-sp-")
	}
	return true
}

func (s *Service) Catalog() ([]CatalogModel, error) {
	out := []CatalogModel{}
	if s.Registry == nil {
		return out, nil
	}
	rows, err := s.Registry.List()
	if err != nil {
		return nil, err
	}
	for _, p := range rows {
		if p.API != extproviders.APIAnthropic && p.API != extproviders.APIOpenAI {
			continue
		}
		if !slices.ContainsFunc(p.Models, func(m extproviders.Model) bool { return qwenOperations[m.ID] != "" }) {
			continue
		}
		base, known := qwenBase(p.BaseURL, s.AllowHTTP)
		unavailable, billing := "", ""
		switch {
		case !known:
			unavailable = "native-route"
		case !p.HasKey:
			unavailable = "credentials"
		default:
			provider, err := s.Registry.Get(p.ID)
			if err != nil {
				return nil, err
			}
			key, err := s.Registry.Key(provider)
			if err != nil {
				return nil, err
			}
			if key == "" || !qwenCredentialOK(base, key) {
				unavailable = "credentials"
			} else {
				billing = qwenBilling(base, key)
			}
		}
		for _, m := range p.Models {
			operation := qwenOperations[m.ID]
			if operation == "" {
				continue
			}
			reason := unavailable
			if reason == "" && operation == "realtime" {
				if billing != "token-plan" {
					reason = "cost-cap"
				} else if s.Realtime == nil {
					reason = "native-route"
				}
			}
			label := m.Label
			if label == "" {
				label = m.ID
			}
			out = append(out, CatalogModel{Proxied: p.Proxied, Provider: p.ID, ProviderName: p.Name, Model: m.ID, Label: label, Operation: operation, Billing: billing, Unavailable: reason})
		}
	}

	return out, nil
}

func (s *Service) qwenTarget(p extproviders.Provider) (target, error) {
	base, ok := qwenBase(p.BaseURL, s.AllowHTTP)
	if !ok {
		return target{}, fmt.Errorf("%w: the selected connection has no DashScope media route", ErrBadRequest)
	}
	key, err := s.Registry.Key(p)
	if err != nil {
		return target{}, err
	}
	if key == "" {
		return target{}, fmt.Errorf("%w: connect a key to the selected media account", ErrBadRequest)
	}
	if !qwenCredentialOK(base, key) {
		return target{}, fmt.Errorf("%w: the connection key does not match the selected QwenCloud plan endpoint", ErrBadRequest)
	}
	return target{base: base, key: key, name: p.Name, qwen: &p}, nil
}

func operationKind(op string) extproviders.MediaKind {
	switch op {
	case "video":
		return extproviders.KindVideo
	case "image":
		return extproviders.KindImage
	case "speech", "realtime":
		return extproviders.KindAudio
	case "transcribe":
		return extproviders.KindTranscript
	}
	return ""
}

func qwenPlan(r Request, tg target) (plan, error) {
	operation := qwenOperations[r.Model]

	if operation == "" || (r.Operation != "" && r.Operation != operation) || !tg.qwen.HasModel(r.Model) || operationKind(operation) != r.Kind {
		return plan{}, fmt.Errorf("%w: the selected connection does not offer this model for %s", ErrBadRequest, r.Kind)
	}
	if len(r.Params) > 0 || r.Allowance != "" {
		return plan{}, fmt.Errorf("%w: unsupported options for this model", ErrBadRequest)
	}
	if operation == "realtime" && qwenBilling(tg.base, tg.key) != "token-plan" {
		return plan{}, fmt.Errorf("%w: realtime on pay-as-you-go cannot guarantee the job budget before the call", ErrBadRequest)
	}
	audioIn := operation == "transcribe" || operation == "realtime"
	if audioIn != (r.InputAudio != "") || (!audioIn && r.Prompt == "") || (audioIn && r.Prompt != "") {
		return plan{}, fmt.Errorf("%w: provide the text or audio input for %s", ErrBadRequest, operation)
	}
	if operation != "video" && (r.Seconds != 0 || r.Ratio != "" || r.Audio != nil || r.Resolution != "") {
		return plan{}, fmt.Errorf("%w: video settings require a video model", ErrBadRequest)
	}
	if operation != "speech" && r.Voice != "" {
		return plan{}, fmt.Errorf("%w: a voice requires a speech synthesis model", ErrBadRequest)
	}
	if len(r.Frames) > 0 && operation != "video" && operation != "image" {
		return plan{}, fmt.Errorf("%w: this model has no image input", ErrBadRequest)
	}
	if operation == "video" {
		if r.Seconds == 0 {
			r.Seconds = 5
		}
		minSec, maxSec := 2, 30
		if qwenBilling(tg.base, tg.key) == "token-plan" {
			minSec, maxSec = 3, 15
		}
		if r.Seconds < minSec || r.Seconds > maxSec {
			return plan{}, fmt.Errorf("%w: video duration must be %d to %d seconds", ErrBadRequest, minSec, maxSec)
		}
		r.Resolution = strings.ToUpper(r.Resolution)
		if r.Resolution == "" {
			r.Resolution = "1080P"
		}
		if !slices.Contains([]string{"480P", "720P", "1080P"}, r.Resolution) || !slices.Contains([]string{"", "adaptive", "21:9", "16:9", "4:3", "1:1", "3:4", "9:16"}, r.Ratio) {
			return plan{}, fmt.Errorf("%w: unsupported video resolution or ratio", ErrBadRequest)
		}
	}
	return plan{req: r, model: extproviders.MediaModel{ID: r.Model, Label: r.Model, Kind: r.Kind}, endpoint: r.Model}, nil
}

// Reference list prices (docs.qwencloud.com/developer-guides/getting-started/model-prices).
// Estimates use the undiscounted rate. Token Plan spends account credits with no pay-as-you-go fallback.
func qwenPrice(pl plan, tg target) float64 {
	if qwenBilling(tg.base, tg.key) == "token-plan" {
		return 0
	}
	r := pl.req
	switch r.Model {
	case "wan3.0-video":
		return float64(r.Seconds) * map[string]float64{"480P": 0.05, "720P": 0.10, "1080P": 0.20}[r.Resolution]
	case "qwen-image-3.0-pro":
		return 0.075 + float64(len(r.Frames))*0.003
	case "wan2.7-image":
		return 0.03
	case "wan2.7-image-pro":
		return 0.075
	case "qwen-audio-3.0-asr-flash":
		return 300 * 0.000035 // the endpoint accepts at most five minutes
	case "qwen-audio-3.0-tts-plus":
		return float64(len(r.Prompt)) * 0.20 / 10000
	default:
		return 0 // realtime is available only on Token Plan
	}
}

const maxAudioBytes = 10 << 20

var audioTypes = map[string]string{".wav": "audio/wav", ".mp3": "audio/mpeg", ".opus": "audio/opus"}

func (s *Service) validateQwenAudio(pl plan) error {
	if pl.req.InputAudio == "" {
		return nil
	}
	if qwenOperations[pl.req.Model] == "realtime" && s.Realtime == nil {
		return fmt.Errorf("%w: realtime is unavailable on this machine", ErrBadRequest)
	}
	f, err := openMediaInput(pl.req.InputAudio, pl.req.FrameOK, maxAudioBytes)
	if err != nil {
		return err
	}
	defer f.Close()
	if audioTypes[strings.ToLower(filepath.Ext(pl.req.InputAudio))] == "" {
		return fmt.Errorf("%w: use WAV, MP3 or Opus input", ErrBadRequest)
	}
	return nil
}

// Open the same authorized regular file that was checked, including after a job waits for a slot.
func openMediaInput(path string, allowed func(string) bool, limit int64) (*os.File, error) {
	refused := fmt.Errorf("%w: input must be a readable regular file within the workspace and size limit", ErrBadRequest)
	if !filepath.IsAbs(path) || allowed == nil {
		return nil, refused
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || !allowed(real) {
		return nil, refused
	}
	// Walk the authorized canonical path from the filesystem root. Each lookup
	// uses the already-open parent and refuses symlinks, including at the leaf.
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	dir, err := unix.Open("/", flags|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, refused
	}
	parts := strings.Split(strings.TrimPrefix(real, "/"), "/")
	for _, component := range parts[:len(parts)-1] {
		next, openErr := unix.Openat(dir, component, flags|unix.O_DIRECTORY, 0)
		unix.Close(dir)
		if openErr != nil {
			return nil, refused
		}
		dir = next
	}
	fd, err := unix.Openat(dir, parts[len(parts)-1], flags|unix.O_NONBLOCK, 0)
	unix.Close(dir)
	if err != nil {
		return nil, refused
	}
	f := os.NewFile(uintptr(fd), real)
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > limit || !allowed(real) {
		f.Close()
		return nil, refused
	}
	return f, nil
}

func inputBytes(path string, allowed func(string) bool, limit int64) ([]byte, error) {
	f, err := openMediaInput(path, allowed, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: could not read media input", ErrBadRequest)
	}
	return data, nil
}
func dataURI(mime string, data []byte) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// A provider may return its own origin or a public CDN. Resolve once and connect to the
// checked address, including after a redirect. No API credentials accompany a result read.
func qwenResultClient(base string, allowHTTP bool) (*http.Client, func()) {
	origin, _ := url.Parse(base)
	port := origin.Port()
	if port == "" {
		port = "443"
		if origin.Scheme == "http" {
			port = "80"
		}
	}
	trusted := net.JoinHostPort(origin.Hostname(), port)
	self := preview.SelfAddresses("")
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(addr, trusted) {
			resolved := preview.ResolvePublic(host, func(name string) ([]string, error) { return net.DefaultResolver.LookupHost(ctx, name) }, self)
			if resolved.Error != "" {
				return nil, errors.New("the result URL does not resolve to a public address")
			}
			addr = net.JoinHostPort(resolved.Address, port)
		}
		return (&net.Dialer{Timeout: 20 * time.Second}).DialContext(ctx, network, addr)
	}
	client := &http.Client{Transport: transport, Timeout: 20 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 8 || req.URL.User != nil || (req.URL.Scheme != "https" && !(allowHTTP && req.URL.Scheme == "http" && req.URL.Host == origin.Host)) {
			return errors.New("invalid media result redirect")
		}
		return nil
	}}
	return client, transport.CloseIdleConnections
}

var qwenTaskID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,255}$`)
var errQwenRetry = errors.New("QwenCloud temporarily unavailable")

type qwenOutput struct {
	Text     string `json:"text"`
	TaskID   string `json:"task_id"`
	Status   string `json:"task_status"`
	VideoURL string `json:"video_url"`
	Audio    struct {
		URL string `json:"url"`
	} `json:"audio"`
	Choices []struct {
		Message struct {
			Content []struct {
				Image string `json:"image"`
			} `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (s *Service) qwenCall(ctx context.Context, tg target, method, path string, body any, async bool) (qwenOutput, error) {
	var empty qwenOutput
	var payload io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return empty, err
		}
		payload = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, tg.base+"/api/v1/"+path, payload)
	if err != nil {
		return empty, err
	}
	req.Header.Set("Authorization", "Bearer "+tg.key)
	req.Header.Set("Content-Type", "application/json")
	if async {
		req.Header.Set("X-DashScope-Async", "enable")
	}
	client := *s.client()
	if s.Client == nil {
		client.Timeout = 5 * time.Minute
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return empty, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return empty, fmt.Errorf("%w (HTTP %d)", errQwenRetry, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return empty, fmt.Errorf("QwenCloud returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Output qwenOutput `json:"output"`
		Code   string     `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&result); err != nil {
		return empty, errors.New("invalid QwenCloud response")
	}
	if result.Code != "" {
		return empty, errors.New("QwenCloud refused the request")
	}
	return result.Output, nil
}

// Reserve this job atomically with the other local Qwen jobs, including synchronous calls
// that do not return a remote task ID. A locally canceled request may already have incurred cost.
func (s *Service) reserveQwen(j *job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.snap.State.Ended() {
		return context.Canceled
	}
	if s.spentTodayLocked()+j.snap.EstimateUSD > s.dailyUSD() {
		return fmt.Errorf("%w: this request would exceed the daily media budget", ErrOverCap)
	}
	j.snap.Submitted = true
	// A synchronous provider may start billing before it returns any task ID. Persist the reservation before sending.
	if err := s.save(j.snap); err != nil {
		j.snap.Submitted = false
		return fmt.Errorf("saving the media budget reservation: %w", err)
	}
	return nil
}

func (s *Service) runQwen(ctx context.Context, j *job, pl plan, tg target) error {
	r := pl.req
	s.settle(j, func(sn *Snapshot) { sn.State, sn.Status = Running, "running" })
	var frames []string
	for _, f := range r.Frames {
		ref := f
		if !isURL(f) {
			raw, err := inputBytes(f, r.FrameOK, maxFrameBytes)
			if err != nil {
				return err
			}
			ref = dataURI(frameExt[strings.ToLower(filepath.Ext(f))], raw)
		}
		frames = append(frames, ref)
	}
	op := qwenOperations[r.Model]
	var parsed hfStatus
	if op == "realtime" {
		raw, err := inputBytes(r.InputAudio, r.FrameOK, maxAudioBytes)
		if err != nil {
			return err
		}
		if err := s.reserveQwen(j); err != nil {
			return err
		}
		wav, transcript, err := s.Realtime(ctx, tg.base, tg.key, r.Model, raw)
		if err != nil {
			return err
		}
		if len(wav) == 0 {
			return errors.New("QwenCloud completed the turn without audio")
		}
		parsed = hfStatus{Bytes: wav, Ext: ".wav", Text: transcript}
	} else {
		method := "services/aigc/multimodal-generation/generation"
		params := map[string]any{}
		var input map[string]any
		switch op {
		case "video":
			method = "services/aigc/video-generation/video-synthesis"
			input = map[string]any{"prompt": r.Prompt}
			if len(frames) > 0 {
				media := []map[string]string{{"type": "first_frame", "url": frames[0]}}
				if len(frames) == 2 {
					media = append(media, map[string]string{"type": "last_frame", "url": frames[1]})
				}
				input["media"] = media
			}
			params["duration"], params["resolution"] = r.Seconds, r.Resolution
			if r.Ratio != "" {
				params["ratio"] = r.Ratio
			}
			if r.Audio != nil {
				params["audio"] = *r.Audio
			}
		case "image":
			content := []map[string]any{}
			for _, f := range frames {
				content = append(content, map[string]any{"image": f})
			}
			content = append(content, map[string]any{"text": r.Prompt})
			input = map[string]any{"messages": []map[string]any{{"role": "user", "content": content}}}
			params["size"] = "1024*1024"
		case "speech":
			method = "services/audio/tts/SpeechSynthesizer"
			voice := r.Voice
			if voice == "" {
				voice = "longanhuan_v3.6"
			}
			input = map[string]any{"text": r.Prompt, "voice": voice, "format": "mp3", "sample_rate": 22050}
		case "transcribe":
			raw, err := inputBytes(r.InputAudio, r.FrameOK, maxAudioBytes)
			if err != nil {
				return err
			}
			ext := strings.ToLower(filepath.Ext(r.InputAudio))
			content := []map[string]any{{"type": "input_audio", "input_audio": map[string]string{"data": dataURI(audioTypes[ext], raw)}}}
			input = map[string]any{"messages": []map[string]any{{"role": "user", "content": content}}}
			params["format"] = strings.TrimPrefix(ext, ".")
		}
		body := map[string]any{"model": r.Model, "input": input}
		if len(params) > 0 {
			body["parameters"] = params
		}
		if err := s.reserveQwen(j); err != nil {
			return err
		}
		out, err := s.qwenCall(ctx, tg, "POST", method, body, op == "video")
		if err != nil {
			return err
		}
		if op == "video" || out.TaskID != "" {
			if !qwenTaskID.MatchString(out.TaskID) {
				return errors.New("QwenCloud did not return a task ID")
			}
			out, err = s.waitQwen(ctx, j, tg, out.TaskID)
			if err != nil {
				return err
			}
		}
		switch op {
		case "video":
			if out.VideoURL != "" {
				parsed.URLs = []string{out.VideoURL}
				parsed.Ext = ".mp4"
			}
		case "speech":
			if out.Audio.URL != "" {
				parsed.URLs = []string{qwenSpeechURL(out.Audio.URL)}
				parsed.Ext = ".mp3"
			}
		case "transcribe":
			if out.Text == "" {
				return errors.New("QwenCloud completed transcription without text")
			}
			parsed.Bytes = []byte(out.Text)
			parsed.Text = out.Text
			parsed.Ext = ".txt"
		case "image":
			for _, choice := range out.Choices {
				for _, part := range choice.Message.Content {
					if part.Image != "" {
						parsed.URLs = append(parsed.URLs, part.Image)
					}
				}
			}
		}
	}
	return s.collect(ctx, j, pl, tg, parsed)
}

func (s *Service) waitQwen(ctx context.Context, j *job, tg target, id string) (qwenOutput, error) {
	s.settle(j, func(sn *Snapshot) { sn.RequestID, sn.Status = id, "PENDING" })
	delay := s.PollFirst
	if delay <= 0 {
		delay = 2 * time.Second
	}
	maxDelay := s.PollMax
	if maxDelay <= 0 {
		maxDelay = 10 * time.Second
	}
	failures := 0
	for {
		select {
		case <-ctx.Done():
			return qwenOutput{}, ctx.Err()
		case <-time.After(delay):
		}
		out, err := s.qwenCall(ctx, tg, "GET", "tasks/"+url.PathEscape(id), nil, false)
		if err != nil {
			if errors.Is(err, errQwenRetry) && failures < 6 {
				failures++
				delay = min(delay*3/2, maxDelay)
				continue
			}
			return out, err
		}
		failures = 0
		switch out.Status {
		case "SUCCEEDED":
			return out, nil
		case "PENDING", "RUNNING":
			s.settle(j, func(sn *Snapshot) { sn.Status = out.Status })
		default:
			return out, fmt.Errorf("QwenCloud task ended with status %q", out.Status)
		}
		delay = min(delay*3/2, maxDelay)
	}
}

// Qwen returns signed HTTP links for its Singapore speech bucket. Upgrade
// only that origin and keep the signed path and query byte-for-byte intact.
func qwenSpeechURL(raw string) string {
	const prefix = "http://dashscope-result-sgp.oss-ap-southeast-1.aliyuncs.com/"
	if strings.HasPrefix(raw, prefix) {
		return "https://" + raw[len("http://"):]
	}
	return raw
}
