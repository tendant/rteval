package speech

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tendant/rteval/media"
)

// Piper speaks with Piper (https://github.com/OHF-Voice/piper1-gpl), run
// as its command-line program. Generator noise is zero, so the same text
// gives the same audio. Voices are downloaded on first use.
type Piper struct {
	// Bin is the piper program: $RTEVAL_PIPER, else piper on PATH.
	Bin string
	// Voice is a Piper voice name such as en_US-ljspeech-high.
	Voice string
	// Dir holds downloaded voices.
	Dir string
	// BaseURL serves voices (default: rhasspy/piper-voices on Hugging Face).
	BaseURL string
	// Logf reports a download.
	Logf func(format string, args ...any)
}

const piperVoices = "https://huggingface.co/rhasspy/piper-voices/resolve/main"

// ID implements Voice. Bump the suffix when synthesis or normalisation
// changes what a text sounds like.
func (p *Piper) ID() string { return "piper/" + p.Voice + "/noise0/v1" }

// Synthesize implements Voice.
func (p *Piper) Synthesize(ctx context.Context, text string) (media.Format, []byte, error) {
	bin := p.Bin
	if bin == "" {
		bin = os.Getenv("RTEVAL_PIPER")
	}
	if bin == "" {
		bin = "piper"
	}
	if _, err := exec.LookPath(bin); err != nil {
		return media.Format{}, nil, fmt.Errorf("piper is not installed (pip install piper-tts, or set RTEVAL_PIPER to its path), or choose a TTS target with --voice: %w", err)
	}
	model, err := p.model(ctx)
	if err != nil {
		return media.Format{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-m", model, "--noise-scale", "0", "--noise-w-scale", "0", "-f", "-")
	// One line: piper reads a line per utterance.
	cmd.Stdin = strings.NewReader(strings.Join(strings.Fields(text), " ") + "\n")
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return media.Format{}, nil, fmt.Errorf("piper: %v: %s", err, lastLine(errb.String()))
	}
	return media.ReadWAV(&out)
}

// model returns the voice's .onnx path, downloading the voice (model
// and its .onnx.json config) if it is not there.
func (p *Piper) model(ctx context.Context) (string, error) {
	onnx := filepath.Join(p.Dir, p.Voice+".onnx")
	if _, err := os.Stat(onnx + ".json"); err == nil {
		if _, err := os.Stat(onnx); err == nil {
			return onnx, nil
		}
	}
	// en_US-ljspeech-high -> en/en_US/ljspeech/high/en_US-ljspeech-high
	parts := strings.Split(p.Voice, "-")
	if len(parts) != 3 || !strings.Contains(parts[0], "_") {
		return "", fmt.Errorf("piper voice %q: want <lang>_<REGION>-<name>-<quality>, e.g. en_US-ljspeech-high", p.Voice)
	}
	lang := strings.SplitN(parts[0], "_", 2)[0]
	base := p.BaseURL
	if base == "" {
		base = piperVoices
	}
	url := strings.Join([]string{base, lang, parts[0], parts[1], parts[2], p.Voice}, "/")
	if p.Logf != nil {
		p.Logf("downloading Piper voice %s to %s", p.Voice, p.Dir)
	}
	if err := os.MkdirAll(p.Dir, 0o755); err != nil {
		return "", err
	}
	// The config last: its presence marks a complete download.
	for _, ext := range []string{".onnx", ".onnx.json"} {
		if err := download(ctx, url+ext, filepath.Join(p.Dir, p.Voice+ext)); err != nil {
			return "", fmt.Errorf("piper voice %s: %w", p.Voice, err)
		}
	}
	return onnx, nil
}

func download(ctx context.Context, url, dst string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("GET %s: %w", url, err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
