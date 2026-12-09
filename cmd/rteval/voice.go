package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/media"
	"github.com/tendant/rteval/speech"
)

const voiceUsage = `voice that speaks scenario text (say:): piper:<voice> or a TTS target (default ` + speech.DefaultVoice + `)`

// voiceFlag adds --voice to a command.
func voiceFlag(fs *flag.FlagSet) *string { return fs.String("voice", "", voiceUsage) }

// speakerFor builds the speaker for a run. Voices open lazily, so a run
// whose scenarios say nothing needs neither Piper nor a TTS target; a
// paid TTS target needs --paid like any other.
func speakerFor(targetsPath, voice string, paid bool) (*speech.Speaker, error) {
	base, err := cacheBase()
	if err != nil {
		return nil, fmt.Errorf("speech cache: %w", err)
	}
	return &speech.Speaker{
		Dir:     filepath.Join(base, "speech"),
		Default: voice,
		Open: func(name string) (speech.Voice, error) {
			if v, ok := strings.CutPrefix(name, "piper:"); ok {
				return &speech.Piper{Voice: v, Dir: filepath.Join(base, "voices"),
					Logf: func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) }}, nil
			}
			tf, err := loadTargets(targetsPath)
			if err != nil {
				return nil, err
			}
			t, err := tf.Get(name)
			if err != nil {
				return nil, fmt.Errorf("%w (a voice is piper:<voice> or a TTS target)", err)
			}
			if err := checkPaid([]target.Config{t}, paid); err != nil {
				return nil, err
			}
			ad, err := adapters().Get(t.Adapter)
			if err != nil {
				return nil, err
			}
			return speech.NewTargetVoice(ad, t)
		},
	}, nil
}

// cmdSpeak writes text as speech, the audio a scenario's say: would send.
func cmdSpeak(ctx context.Context, args []string) int {
	fs := newFlags("speak")
	voice := voiceFlag(fs)
	out := fs.String("o", "", "WAV file to write (required)")
	targetsPath := fs.String("targets", "targets.yaml", "targets file (for a TTS target voice)")
	paid := fs.Bool("paid", false, "allow a TTS target marked paid: true")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: rteval speak \"text\" -o out.wav [--voice V]")
		fmt.Fprintln(os.Stderr, "writes the audio a scenario's say: sends (16 kHz mono, silence trimmed), from the same cache")
		fs.PrintDefaults()
	}
	words, err := parseInterspersed(fs, args)
	if err != nil {
		return result.ExitUsage
	}
	text := strings.Join(words, " ")
	if strings.TrimSpace(text) == "" || *out == "" {
		fs.Usage()
		return result.ExitUsage
	}
	sp, err := speakerFor(*targetsPath, *voice, *paid)
	if err != nil {
		return usageErr(err)
	}
	path, err := sp.Speak(ctx, "", text)
	if err != nil {
		fmt.Fprintf(os.Stderr, "rteval: speak: %v\n", err)
		return result.ExitError
	}
	f, pcm, err := media.ReadWAVFile(path)
	if err == nil {
		err = media.WriteWAVFile(*out, f, pcm)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "rteval: speak: %v\n", err)
		return result.ExitError
	}
	fmt.Printf("%s (%.2fs)\n", *out, f.Duration(len(pcm)).Seconds())
	return result.ExitOK
}
