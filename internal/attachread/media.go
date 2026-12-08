package attachread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	speechPrompt = "Расшифруй речь из записи дословно, на том языке, на котором её говорят: не переводи, не пересказывай и не исправляй. " +
		"Английские слова и названия (ClickHouse, Telegram, Friday) пиши как они звучат, латиницей. Говорят люди из IT и бизнеса: " +
		"слова вроде «прод» (production), «деплой», «релиз», «дедлайн», «созвон» — рабочие, не исправляй их на созвучные. Только текст сказанного, без пояснений, " +
		"заголовков и тайм-кодов. Цифры, даты, имена, суммы — как сказаны. Если речи нет или слов не разобрать — ответь ровно: [нет речи]."
	photoPrompt = "Это картинка из переписки (фото, скриншот, документ, афиша, чек). Ответь двумя блоками:\n" +
		"Описание: одно-два предложения — что на картинке.\n" +
		"Текст: ВЕСЬ текст, который на ней виден, дословно, строка за строкой (даты, время, суммы, имена, ссылки, номера — точно как написано). " +
		"Если текста нет — «нет». Ничего не придумывай и не домысливай."
	framesPrompt = "Это несколько кадров из одного видео по порядку. Ответь двумя блоками:\n" +
		"Описание: одно-два предложения — что происходит.\n" +
		"Текст: весь читаемый текст на кадрах дословно; если его нет — «нет». Ничего не придумывай."
	noSpeech = "[нет речи]"
)

// voice reads speech: the source's own transcription first (free), then a cheap audio model.
func (r *run) voice(ctx context.Context, it Item) (string, string, error) {
	if it.Native != nil {
		if text, err := it.Native(ctx); err == nil && strings.TrimSpace(text) != "" {
			return text, "native", nil
		}
	}
	if r.e.Transcribe != nil {
		if text, ok := r.subscription(ctx, it.Path); ok {
			return text, "chatgpt", nil
		}
	}
	text, via, err := r.speech(ctx, it.Path, it.Caption)
	if err != nil {
		return "", via, err
	}
	return text, via, nil
}

// subscription asks the free recognition of the ChatGPT plan; ok is false when it gave no text (down, signed out,
// silence or music), so that the paid models get their turn.
func (r *run) subscription(ctx context.Context, path string) (string, bool) {
	pcm, err := pcmOf(ctx, path)
	if err != nil {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	text, err := r.e.Transcribe(cctx, pcm)
	text = strings.TrimSpace(text)
	if err != nil || len([]rune(text)) < 2 {
		return "", false
	}
	return text, true
}

// pcmOf gives the sound of a file as mono 16 kHz 16-bit PCM (ffmpeg), at most 20 minutes of it.
func pcmOf(ctx context.Context, path string) ([]byte, error) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, "-nostdin", "-v", "error", "-i", path, "-vn", "-t", "1200", "-ac", "1", "-ar", "16000", "-f", "s16le", "-")
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil || out.Len() < 3200 {
		return nil, errors.New("no sound")
	}
	return out.Bytes(), nil
}

// speech sends the sound of a file to an audio model.
func (r *run) speech(ctx context.Context, path, caption string) (string, string, error) {
	data, format, cleanup, err := audioOf(ctx, path)
	if err != nil {
		return "", "", err
	}
	defer cleanup()
	prompt := speechPrompt
	if c := strings.TrimSpace(caption); c != "" {
		prompt += "\nПодпись к записи (для контекста, не включай в ответ): " + clip(c, 300)
	}
	m := r.e.Models.fill()
	text, via, err := r.askChain(ctx, m.Speech, m.SpeechFallback, "", []part{textPart(prompt), audioPart(format, data)}, 4000, Voice)
	if err != nil {
		return "", via, err
	}
	if strings.EqualFold(strings.TrimSpace(text), noSpeech) {
		return "", via, nil
	}
	return text, via, nil
}

// audioOf gives the sound of a file as a small mono mp3 (ffmpeg), or the file itself in its own format.
func audioOf(ctx context.Context, path string) (data []byte, format string, cleanup func(), err error) {
	cleanup = func() {}
	if bin, lerr := exec.LookPath("ffmpeg"); lerr == nil {
		dir, derr := os.MkdirTemp("", "attach-")
		if derr != nil {
			return nil, "", cleanup, derr
		}
		cleanup = func() { _ = os.RemoveAll(dir) }
		out := filepath.Join(dir, "a.mp3")
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, bin, "-nostdin", "-v", "error", "-i", path, "-vn", "-ac", "1", "-ar", "16000", "-b:a", "32k", "-f", "mp3", out)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if cmd.Run() != nil {
			cleanup()
			return nil, "", func() {}, fmt.Errorf("no sound: %s", clip(strings.TrimSpace(stderr.String()), 120))
		}
		b, rerr := os.ReadFile(out)
		if rerr != nil || len(b) < 400 {
			cleanup()
			return nil, "", func() {}, errors.New("no sound")
		}
		return b, "mp3", cleanup, nil
	}
	b, rerr := os.ReadFile(path)
	if rerr != nil {
		return nil, "", cleanup, rerr
	}
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(path), ".")) {
	case "mp3", "wav", "flac", "aac", "m4a":
		format = strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	default:
		format = "ogg"
	}
	return b, format, cleanup, nil
}

// photo describes a picture and reads every word on it.
func (r *run) photo(ctx context.Context, it Item) (string, string, error) {
	b, err := os.ReadFile(it.Path)
	if err != nil {
		return "", "", err
	}
	mime := it.Mime
	if !strings.HasPrefix(mime, "image/") {
		mime = sniffImage(b)
	}
	prompt := photoPrompt
	if c := strings.TrimSpace(it.Caption); c != "" {
		prompt += "\nПодпись к картинке (для контекста, не включай в ответ): " + clip(c, 300)
	}
	m := r.e.Models.fill()
	text, via, err := r.askChain(ctx, m.Vision, m.VisionFallback, "", []part{textPart(prompt), imagePart(mime, b)}, 3000, Photo)
	return text, via, err
}

func sniffImage(b []byte) string {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG")):
		return "image/png"
	case bytes.HasPrefix(b, []byte("RIFF")) && len(b) > 12 && string(b[8:12]) == "WEBP":
		return "image/webp"
	case bytes.HasPrefix(b, []byte("GIF8")):
		return "image/gif"
	}
	return "image/jpeg"
}

// video reads a few frames and the sound of a video or a round video message.
func (r *run) video(ctx context.Context, it Item) (string, string, error) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", "", errors.New("no ffmpeg")
	}
	dir, err := os.MkdirTemp("", "attach-v-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(dir)
	length := probeSeconds(ctx, it.Path)
	if length <= 0 {
		length = float64(it.Seconds)
	}
	if length > MaxVideoSec {
		return "", "", errors.New("too long")
	}
	var frames []part
	for i, at := range []float64{0.12, 0.5, 0.88} {
		out := filepath.Join(dir, fmt.Sprintf("f%d.jpg", i))
		cctx, cancel := context.WithTimeout(ctx, 40*time.Second)
		cmd := exec.CommandContext(cctx, bin, "-nostdin", "-v", "error", "-ss", strconv.FormatFloat(length*at, 'f', 2, 64), "-i", it.Path,
			"-frames:v", "1", "-vf", "scale=768:-2", "-q:v", "5", "-y", out)
		err := cmd.Run()
		cancel()
		if err != nil {
			continue
		}
		if b, err := os.ReadFile(out); err == nil && len(b) > 200 {
			frames = append(frames, imagePart("image/jpeg", b))
		}
	}
	// The frames and the sound are read at the same time: a person (and the filter) waits for the longer one.
	var (
		wg                     sync.WaitGroup
		desc, descVia, descErr = "", "", error(nil)
		speechText, speechVia  = "", ""
		speechErr              error
	)
	if len(frames) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m := r.e.Models.fill()
			prompt := framesPrompt
			if c := strings.TrimSpace(it.Caption); c != "" {
				prompt += "\nПодпись (для контекста, не включай в ответ): " + clip(c, 300)
			}
			desc, descVia, descErr = r.askChain(ctx, m.Vision, m.VisionFallback, "", append([]part{textPart(prompt)}, frames...), 2000, Video)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		// The sound is read as a voice: Telegram's own transcription, the ChatGPT plan's, then an audio model.
		speechText, speechVia, speechErr = r.voice(ctx, it)
	}()
	wg.Wait()
	var lines []string
	via := descVia
	if desc != "" {
		lines = append(lines, desc)
	}
	if strings.TrimSpace(speechText) != "" {
		lines = append(lines, "Речь: "+strings.TrimSpace(speechText))
		if via == "" {
			via = speechVia
		} else {
			via += "+" + speechVia
		}
	}
	if len(lines) == 0 {
		if descErr != nil {
			return "", via, descErr
		}
		return "", via, speechErr
	}
	return strings.Join(lines, "\n"), via, nil
}

func probeSeconds(ctx context.Context, path string) float64 {
	bin, err := exec.LookPath("ffprobe")
	if err != nil {
		return 0
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, bin, "-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path).Output()
	if err != nil {
		return 0
	}
	f, _ := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	return f
}
