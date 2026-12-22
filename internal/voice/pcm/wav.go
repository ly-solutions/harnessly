package pcm

import "encoding/binary"

// WAV wraps signed little-endian mono PCM16 samples in a WAV container at the given sample rate.
func WAV(pcm []byte, sampleRate uint32) []byte {
	b := make([]byte, 44, 44+len(pcm))
	copy(b[0:], "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+len(pcm)))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1) // PCM
	binary.LittleEndian.PutUint16(b[22:], 1) // mono
	binary.LittleEndian.PutUint32(b[24:], sampleRate)
	binary.LittleEndian.PutUint32(b[28:], sampleRate*2)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(pcm)))
	return append(b, pcm...)
}

// Quietest is where in the samples (mono PCM16, little-endian; positions count samples) the quietest frame of from..to
// begins: a cut there goes through a pause, not through a word. It is to when the range is shorter than a frame.
func Quietest(pcm []byte, from, to, frame int) int {
	best, at := -1.0, to
	for i := from; i+frame <= to; i += frame {
		if e := Energy(pcm[2*i : 2*(i+frame)]); best < 0 || e < best {
			best, at = e, i
		}
	}
	return at
}

// Energy is the sum of the squares of the samples.
func Energy(pcm []byte) float64 {
	var sum float64
	for i := 0; i+1 < len(pcm); i += 2 {
		v := float64(int16(binary.LittleEndian.Uint16(pcm[i:])))
		sum += v * v
	}
	return sum
}
