// Package audio implements the signal oracle (design §16, §17 TTS):
//
//	audio:
//	  file: output.wav        # default; a file in the run's media directory
//	  min_duration: 500ms
//	  max_duration: 20s
//	  sample_rate: 24000      # expected
//	  channels: 1             # expected
//	  min_rms: 0.01           # not silent (default 0.005 when omitted? no: only when set)
//	  max_clipping: 0.001     # fraction of samples at full scale
//	  max_leading_silence: 1s # before the first audible frame
//
// Every constraint is optional; the oracle always checks that the file
// exists and decodes, and always reports duration, sample rate, RMS, peak,
// clipping ratio and leading silence so reports carry the numbers even
// when nothing is asserted.
package audio

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/media"
)

// Kind is the oracle kind.
const Kind = "audio"

// Register adds the oracle to r.
func Register(r *oracle.Registry) { r.Register(Kind, New) }

type params struct {
	File              string            `yaml:"file"`
	MinDuration       scenario.Duration `yaml:"min_duration"`
	MaxDuration       scenario.Duration `yaml:"max_duration"`
	SampleRate        int               `yaml:"sample_rate"`
	Channels          int               `yaml:"channels"`
	MinRMS            *float64          `yaml:"min_rms"`
	MaxClipping       *float64          `yaml:"max_clipping"`
	MaxLeadingSilence scenario.Duration `yaml:"max_leading_silence"`
	// SilenceThreshold is the RMS below which a 20ms frame counts as silent
	// for leading-silence measurement (default 0.005).
	SilenceThreshold float64 `yaml:"silence_threshold"`
}

// Oracle is a configured audio check.
type Oracle struct{ p params }

// New builds the oracle from its declaration.
func New(decl scenario.Oracle) (oracle.Oracle, error) {
	var p params
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if p.File == "" {
		p.File = "output.wav"
	}
	if strings.Contains(p.File, "/") || strings.Contains(p.File, "..") {
		return nil, fmt.Errorf("file must be a name inside the run's media directory")
	}
	if p.SilenceThreshold <= 0 {
		p.SilenceThreshold = 0.005
	}
	if p.MinRMS != nil && *p.MinRMS < 0 || p.MaxClipping != nil && (*p.MaxClipping < 0 || *p.MaxClipping > 1) {
		return nil, fmt.Errorf("min_rms must be >= 0 and max_clipping in [0,1]")
	}
	return &Oracle{p: p}, nil
}

// Name implements oracle.Oracle.
func (o *Oracle) Name() string { return "audio(" + o.p.File + ")" }

// Stats are the measured properties of a PCM16 file.
type Stats struct {
	Duration       time.Duration
	SampleRate     int
	Channels       int
	RMS            float64
	Peak           float64
	ClippingRatio  float64
	LeadingSilence time.Duration
}

// Analyze computes Stats for PCM16 audio.
func Analyze(f media.Format, pcm []byte, silenceThreshold float64) Stats {
	st := Stats{Duration: f.Duration(len(pcm)), SampleRate: f.SampleRate, Channels: f.Channels, RMS: media.RMS(pcm)}
	n := len(pcm) / 2
	clipped := 0
	for i := 0; i < n; i++ {
		v := int16(binary.LittleEndian.Uint16(pcm[i*2:]))
		a := math.Abs(float64(v)) / math.MaxInt16
		if a > st.Peak {
			st.Peak = a
		}
		if v == math.MaxInt16 || v == math.MinInt16 {
			clipped++
		}
	}
	if n > 0 {
		st.ClippingRatio = float64(clipped) / float64(n)
	}
	frames := media.Frames(f, pcm, 20*time.Millisecond)
	lead := 0
	for _, fr := range frames {
		if media.RMS(fr) >= silenceThreshold {
			break
		}
		lead++
	}
	if lead == len(frames) {
		st.LeadingSilence = st.Duration // entirely silent
	} else {
		st.LeadingSilence = time.Duration(lead) * 20 * time.Millisecond
	}
	return st
}

// Evaluate implements oracle.Oracle.
func (o *Oracle) Evaluate(in oracle.Input) result.OracleResult {
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{"metric": "agent_audio_duration_ms"}}
	path := in.MediaPath(o.p.File)
	if path == "" {
		res.Outcome = result.ERROR
		res.Reason = "no media directory available (replaying a timeline without media?)"
		return res
	}
	f, pcm, err := media.ReadWAVFile(path)
	if err != nil {
		res.Outcome = result.FAIL
		res.Reason = "undecodable: " + err.Error()
		return res
	}
	st := Analyze(f, pcm, o.p.SilenceThreshold)
	res.Measured["value_ms"] = float64(st.Duration.Microseconds()) / 1000
	res.Measured["sample_rate"] = st.SampleRate
	res.Measured["channels"] = st.Channels
	res.Measured["rms"] = st.RMS
	res.Measured["peak"] = st.Peak
	res.Measured["clipping_ratio"] = st.ClippingRatio
	res.Measured["leading_silence_ms"] = st.LeadingSilence.Milliseconds()

	var why []string
	if len(pcm) == 0 {
		why = append(why, "no audio captured")
	}
	if o.p.MinDuration > 0 && st.Duration < o.p.MinDuration.D() {
		why = append(why, fmt.Sprintf("duration %v < min %v", st.Duration.Round(time.Millisecond), o.p.MinDuration))
	}
	if o.p.MaxDuration > 0 && st.Duration > o.p.MaxDuration.D() {
		why = append(why, fmt.Sprintf("duration %v > max %v", st.Duration.Round(time.Millisecond), o.p.MaxDuration))
	}
	if o.p.SampleRate > 0 && st.SampleRate != o.p.SampleRate {
		why = append(why, fmt.Sprintf("sample rate %d != %d", st.SampleRate, o.p.SampleRate))
	}
	if o.p.Channels > 0 && st.Channels != o.p.Channels {
		why = append(why, fmt.Sprintf("channels %d != %d", st.Channels, o.p.Channels))
	}
	if o.p.MinRMS != nil && st.RMS < *o.p.MinRMS {
		why = append(why, fmt.Sprintf("rms %.4f < min %.4f (silent?)", st.RMS, *o.p.MinRMS))
	}
	if o.p.MaxClipping != nil && st.ClippingRatio > *o.p.MaxClipping {
		why = append(why, fmt.Sprintf("clipping %.4f > max %.4f", st.ClippingRatio, *o.p.MaxClipping))
	}
	if o.p.MaxLeadingSilence > 0 && st.LeadingSilence > o.p.MaxLeadingSilence.D() {
		why = append(why, fmt.Sprintf("leading silence %v > max %v", st.LeadingSilence, o.p.MaxLeadingSilence))
	}
	if len(why) == 0 {
		res.Outcome = result.PASS
		return res
	}
	res.Outcome = result.FAIL
	res.Reason = strings.Join(why, "; ")
	return res
}
