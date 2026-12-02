package engine

import (
	"encoding/binary"
	"math"

	"github.com/ly-solutions/harnessly/internal/voice/pcm"
)

const sampleRate = 16000

func wav(samples []byte) []byte { return pcm.WAV(samples, sampleRate) }

// rms is the loudness of PCM16 samples, 0..1.
func rms(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[2*i:]))) / 32768
		sum += v * v
	}
	return math.Sqrt(sum / float64(n))
}
