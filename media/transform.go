package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"os/exec"
	"strconv"
	"time"
)

// Transform describes a degradation applied to a fixture before it is
// sent, so a scenario can slice results by condition (design §17, §27).
// Steps apply in order: resample, codec round trip, noise.
type Transform struct {
	// SampleRate resamples to this rate (Hz) via ffmpeg; 0 keeps the rate.
	SampleRate int `yaml:"sample_rate,omitempty" json:"sample_rate,omitempty"`
	// Codec round-trips through a lossy codec: "g711u" (8 kHz μ-law).
	Codec string `yaml:"codec,omitempty" json:"codec,omitempty"`
	// SNRDB mixes white noise at this signal-to-noise ratio; nil = none.
	SNRDB *float64 `yaml:"snr_db,omitempty" json:"snr_db,omitempty"`
	// Seed makes the noise deterministic (default 1).
	Seed int64 `yaml:"seed,omitempty" json:"seed,omitempty"`
	// NoiseTail extends the noise this long past the fixture, at the
	// level the speech set, so background noise does not stop when the
	// user does. Apply appends it; TailBytes says how much it is.
	NoiseTail time.Duration `yaml:"noise_tail,omitempty" json:"noise_tail,omitempty"`
}

// TailBytes is the length of the noise tail Apply appended, in f.
func (t Transform) TailBytes(f Format) int {
	if t.SNRDB == nil || t.NoiseTail <= 0 {
		return 0
	}
	return f.FrameBytes(t.NoiseTail)
}

// IsZero reports whether the transform does nothing.
func (t Transform) IsZero() bool { return t.SampleRate == 0 && t.Codec == "" && t.SNRDB == nil }

// String describes the transform for timeline attributes.
func (t Transform) String() string {
	var b bytes.Buffer
	if t.SampleRate != 0 {
		fmt.Fprintf(&b, "resample=%d ", t.SampleRate)
	}
	if t.Codec != "" {
		fmt.Fprintf(&b, "codec=%s ", t.Codec)
	}
	if t.SNRDB != nil {
		fmt.Fprintf(&b, "snr_db=%g ", *t.SNRDB)
	}
	if t.NoiseTail > 0 {
		fmt.Fprintf(&b, "noise_tail=%s ", t.NoiseTail)
	}
	return string(bytes.TrimSpace(b.Bytes()))
}

// Validate checks the transform is expressible.
func (t Transform) Validate() error {
	if t.SampleRate < 0 || (t.SampleRate > 0 && t.SampleRate < 8000) {
		return fmt.Errorf("sample_rate must be >= 8000")
	}
	switch t.Codec {
	case "", "g711u":
	default:
		return fmt.Errorf("codec %q not supported (g711u)", t.Codec)
	}
	return nil
}

// Apply runs the transform and returns the resulting audio and format.
func (t Transform) Apply(ctx context.Context, f Format, pcm []byte) (Format, []byte, error) {
	if err := t.Validate(); err != nil {
		return f, nil, err
	}
	var err error
	if t.SampleRate != 0 && t.SampleRate != f.SampleRate {
		if pcm, err = Resample(ctx, f, pcm, t.SampleRate); err != nil {
			return f, nil, err
		}
		f.SampleRate = t.SampleRate
	}
	if t.Codec == "g711u" {
		// G.711 is an 8 kHz codec: go there and back so the band-limiting
		// is part of the degradation, then return to the working rate.
		work := f
		if f.SampleRate != 8000 {
			if pcm, err = Resample(ctx, f, pcm, 8000); err != nil {
				return f, nil, err
			}
			work.SampleRate = 8000
		}
		pcm = MuLawDecode(MuLawEncode(pcm))
		if f.SampleRate != 8000 {
			if pcm, err = Resample(ctx, work, pcm, f.SampleRate); err != nil {
				return f, nil, err
			}
		}
	}
	if t.SNRDB != nil {
		seed := t.Seed
		if seed == 0 {
			seed = 1
		}
		sig := RMS(pcm) // the speech sets the level, not the tail's silence
		if n := t.TailBytes(f); n > 0 {
			pcm = append(append([]byte(nil), pcm...), make([]byte, n)...)
		}
		pcm = mixNoiseAt(pcm, sig, *t.SNRDB, seed)
	}
	return f, pcm, nil
}

// Resample converts PCM16 to another rate with ffmpeg (design §21: no
// custom DSP stack). It needs ffmpeg on PATH.
func Resample(ctx context.Context, f Format, pcm []byte, rate int) ([]byte, error) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		return nil, fmt.Errorf("resample needs ffmpeg on PATH: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-loglevel", "error",
		"-f", "s16le", "-ar", strconv.Itoa(f.SampleRate), "-ac", strconv.Itoa(f.Channels), "-i", "pipe:0",
		"-f", "s16le", "-ar", strconv.Itoa(rate), "-ac", strconv.Itoa(f.Channels), "pipe:1")
	cmd.Stdin = bytes.NewReader(pcm)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("ffmpeg resample: %v: %s", err, bytes.TrimSpace(errb.Bytes()))
	}
	return out.Bytes(), nil
}

// MixNoise adds white noise so that signal power / noise power = snrDB,
// using the signal's own RMS as reference. Deterministic for a seed.
func MixNoise(pcm []byte, snrDB float64, seed int64) []byte {
	return mixNoiseAt(pcm, RMS(pcm), snrDB, seed)
}

// mixNoiseAt mixes noise at snrDB below a signal of RMS sig.
func mixNoiseAt(pcm []byte, sig, snrDB float64, seed int64) []byte {
	if sig == 0 {
		return pcm
	}
	noiseRMS := sig / math.Pow(10, snrDB/20)
	// Uniform noise in [-1,1] has RMS 1/sqrt(3).
	amp := noiseRMS * math.Sqrt(3)
	rng := rand.New(rand.NewSource(seed))
	out := make([]byte, len(pcm))
	for i := 0; i+1 < len(pcm); i += 2 {
		s := float64(int16(binary.LittleEndian.Uint16(pcm[i:]))) / math.MaxInt16
		s += amp * (rng.Float64()*2 - 1)
		binary.LittleEndian.PutUint16(out[i:], uint16(clamp16(s*math.MaxInt16)))
	}
	return out
}

func clamp16(v float64) int16 {
	if v > math.MaxInt16 {
		return math.MaxInt16
	}
	if v < math.MinInt16 {
		return math.MinInt16
	}
	return int16(v)
}

// G.711 μ-law (ITU-T G.711), the telephony codec: 8-bit companded
// samples with the classic 33-bias segment encoding.

const muLawBias = 0x84
const muLawClip = 32635

// MuLawEncode compresses PCM16 to μ-law bytes.
func MuLawEncode(pcm []byte) []byte {
	out := make([]byte, len(pcm)/2)
	for i := range out {
		out[i] = muLawEncodeSample(int16(binary.LittleEndian.Uint16(pcm[i*2:])))
	}
	return out
}

// MuLawDecode expands μ-law bytes to PCM16.
func MuLawDecode(ulaw []byte) []byte {
	out := make([]byte, len(ulaw)*2)
	for i, u := range ulaw {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(muLawDecodeSample(u)))
	}
	return out
}

func muLawEncodeSample(s int16) byte {
	sign := byte(0)
	v := int(s)
	if v < 0 {
		v = -v
		sign = 0x80
	}
	if v > muLawClip {
		v = muLawClip
	}
	v += muLawBias
	exp := 7
	for mask := 0x4000; exp > 0 && v&mask == 0; mask >>= 1 {
		exp--
	}
	mant := (v >> (exp + 3)) & 0x0F
	return ^(sign | byte(exp<<4) | byte(mant))
}

func muLawDecodeSample(u byte) int16 {
	u = ^u
	sign := u & 0x80
	exp := int(u>>4) & 0x07
	mant := int(u & 0x0F)
	v := ((mant << 3) + muLawBias) << exp
	v -= muLawBias
	if sign != 0 {
		return int16(-v)
	}
	return int16(v)
}
