// Package media holds the small amount of audio handling the framework
// needs itself: PCM16 synthesis for fixtures and mocks, energy measurement
// for a toy VAD, and WAV read/write. Anything heavier is delegated to
// ffmpeg (design §21).
package media

import (
	"encoding/binary"
	"math"
	"time"
)

// Format describes PCM16 audio.
type Format struct {
	SampleRate int
	Channels   int
}

// Default is the framework's baseline stream format.
var Default = Format{SampleRate: 16000, Channels: 1}

// BytesPerSecond returns the PCM16 byte rate.
func (f Format) BytesPerSecond() int { return f.SampleRate * f.Channels * 2 }

// FrameBytes returns the byte length of a frame of duration d.
func (f Format) FrameBytes(d time.Duration) int {
	n := int(int64(f.BytesPerSecond()) * int64(d) / int64(time.Second))
	return n - n%(2*f.Channels) // whole samples
}

// Duration returns the media duration of n bytes.
func (f Format) Duration(n int) time.Duration {
	if f.BytesPerSecond() == 0 {
		return 0
	}
	return time.Duration(int64(n) * int64(time.Second) / int64(f.BytesPerSecond()))
}

// Tone synthesises a sine wave at freq Hz and amplitude in [0,1].
func Tone(f Format, freq float64, amplitude float64, d time.Duration) []byte {
	n := f.FrameBytes(d)
	out := make([]byte, n)
	samples := n / 2 / f.Channels
	for i := 0; i < samples; i++ {
		v := int16(amplitude * math.MaxInt16 * math.Sin(2*math.Pi*freq*float64(i)/float64(f.SampleRate)))
		for c := 0; c < f.Channels; c++ {
			binary.LittleEndian.PutUint16(out[(i*f.Channels+c)*2:], uint16(v))
		}
	}
	return out
}

// Silence returns d of digital silence.
func Silence(f Format, d time.Duration) []byte { return make([]byte, f.FrameBytes(d)) }

// RMS returns the root-mean-square level of PCM16 samples in [0,1].
func RMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sum float64
	for i := 0; i < n; i++ {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[i*2:]))) / math.MaxInt16
		sum += s * s
	}
	return math.Sqrt(sum / float64(n))
}

// Frames splits pcm into frames of duration d; the last frame may be short.
func Frames(f Format, pcm []byte, d time.Duration) [][]byte {
	size := f.FrameBytes(d)
	if size <= 0 {
		return [][]byte{pcm}
	}
	var out [][]byte
	for len(pcm) > 0 {
		n := size
		if n > len(pcm) {
			n = len(pcm)
		}
		out = append(out, pcm[:n])
		pcm = pcm[n:]
	}
	return out
}
