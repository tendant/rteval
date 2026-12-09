// Package speech turns scenario text into user audio, so a scenario can
// say `say: Actually, make that New York instead.` instead of shipping a
// recording. Each text is synthesised once per voice, before any session
// starts (synthesis must not eat into a scenario's timing), and cached
// with its text beside it, so the cached file is an ordinary fixture with
// a reference transcript.
package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/media"
)

// DefaultVoice is the voice used when neither the run nor the scenario
// names one: Piper with the public-domain LJ Speech voice, the voice of
// the committed fixtures.
const DefaultVoice = "piper:en_US-ljspeech-high"

// Voice synthesises speech.
type Voice interface {
	// ID identifies the voice and everything that changes its output;
	// it is part of the cache key.
	ID() string
	Synthesize(ctx context.Context, text string) (media.Format, []byte, error)
}

// Speaker speaks texts and caches the audio. A run has one voice, its
// Default; Speak can name another (rteval speak, tests).
type Speaker struct {
	// Dir holds the cached audio.
	Dir string
	// Default is the voice for texts that name none (DefaultVoice if
	// empty).
	Default string
	// Open builds a voice from its name: "piper:<voice>" or a TTS target.
	Open func(name string) (Voice, error)

	mu     sync.Mutex
	voices map[string]Voice
}

// Speak returns the path of a 16 kHz mono WAV of text in the named voice
// ("" for the default), synthesising it on first use.
func (s *Speaker) Speak(ctx context.Context, voice, text string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.speak(ctx, voice, text)
}

func (s *Speaker) speak(ctx context.Context, name, text string) (string, error) {
	if name == "" {
		name = s.Default
	}
	if name == "" {
		name = DefaultVoice
	}
	v, ok := s.voices[name]
	if !ok {
		var err error
		if v, err = s.Open(name); err != nil {
			return "", fmt.Errorf("voice %s: %w", name, err)
		}
		if s.voices == nil {
			s.voices = map[string]Voice{}
		}
		s.voices[name] = v
	}
	sum := sha256.Sum256([]byte(v.ID() + "\n" + text))
	base := filepath.Join(s.Dir, hex.EncodeToString(sum[:8]))
	wav := base + ".wav"
	if _, err := os.Stat(wav); err == nil {
		return wav, nil
	}
	f, pcm, err := v.Synthesize(ctx, text)
	if err != nil {
		return "", fmt.Errorf("voice %s: %q: %w", name, text, err)
	}
	if f, pcm, err = normalize(ctx, f, pcm); err != nil {
		return "", fmt.Errorf("voice %s: %w", name, err)
	}
	if len(pcm) == 0 {
		return "", fmt.Errorf("voice %s: %q came out silent", name, text)
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	// The text first: a .wav without its .txt is never served.
	if err := writeAtomic(base+".txt", []byte(text+"\n")); err != nil {
		return "", err
	}
	tmp := wav + ".tmp"
	if err := media.WriteWAVFile(tmp, f, pcm); err != nil {
		return "", err
	}
	return wav, os.Rename(tmp, wav)
}

// Prepare speaks every text sc says (send_audio say, spoken replies) and
// records the audio's path in the scenario. It is idempotent and safe to
// call from concurrent runs of one scenario.
func (s *Speaker) Prepare(ctx context.Context, sc *scenario.Scenario) error {
	if !Needs(sc) {
		return nil
	}
	if s == nil {
		return fmt.Errorf("scenario %s says text but the run has no voice", sc.Name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, st := range sc.Steps {
		if sa := st.SendAudio; sa != nil && sa.Say != "" && sa.Spoken == "" {
			p, err := s.speak(ctx, "", sa.Say)
			if err != nil {
				return fmt.Errorf("steps[%d]: %w", i, err)
			}
			sa.Spoken = p
		}
	}
	if sc.User != nil {
		for i := range sc.User.Replies {
			r := &sc.User.Replies[i]
			if r.Say != nil && r.Say.Speak && r.Say.Spoken == "" {
				p, err := s.speak(ctx, "", r.Say.Text)
				if err != nil {
					return fmt.Errorf("reply %s: %w", r.ID, err)
				}
				r.Say.Spoken = p
			}
		}
	}
	return nil
}

// Needs reports whether sc says any text that a voice must speak.
func Needs(sc *scenario.Scenario) bool {
	for _, st := range sc.Steps {
		if st.SendAudio != nil && st.SendAudio.Say != "" {
			return true
		}
	}
	if sc.User != nil {
		for _, r := range sc.User.Replies {
			if r.Say != nil && r.Say.Speak {
				return true
			}
		}
	}
	return false
}

// normalize makes synthesised speech a fixture like the committed ones:
// mono, 16 kHz, silence at both ends trimmed, so latency measured from
// the end of the user's audio starts when the speech ends.
func normalize(ctx context.Context, f media.Format, pcm []byte) (media.Format, []byte, error) {
	if f.Channels != 1 {
		return f, nil, fmt.Errorf("voice gave %d channels, want mono", f.Channels)
	}
	if f.SampleRate != media.Default.SampleRate {
		var err error
		if pcm, err = media.Resample(ctx, f, pcm, media.Default.SampleRate); err != nil {
			return f, nil, err
		}
		f = media.Default
	}
	return f, Trim(pcm, -50), nil
}

// Trim drops the samples before the first and after the last whose level
// reaches thresholdDB (dBFS), as ffmpeg's silenceremove does for the
// committed fixtures.
func Trim(pcm []byte, thresholdDB float64) []byte {
	limit := int(math.Round(32768 * math.Pow(10, thresholdDB/20)))
	loud := func(i int) bool {
		v := int(int16(uint16(pcm[2*i]) | uint16(pcm[2*i+1])<<8))
		return v >= limit || v <= -limit
	}
	n := len(pcm) / 2
	first, last := 0, n-1
	for first < n && !loud(first) {
		first++
	}
	for last >= first && !loud(last) {
		last--
	}
	return pcm[2*first : 2*(last+1)]
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
