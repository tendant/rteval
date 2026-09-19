package audio

import (
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/media"
	"gopkg.in/yaml.v3"
)

func build(t *testing.T, doc string) oracle.Oracle {
	t.Helper()
	var d scenario.Oracle
	if err := yaml.Unmarshal([]byte(doc), &d); err != nil {
		t.Fatal(err)
	}
	r := oracle.NewRegistry()
	Register(r)
	os, err := r.Build(&scenario.Scenario{Oracles: []scenario.Oracle{d}})
	if err != nil {
		t.Fatalf("%s: %v", doc, err)
	}
	return os[0]
}

func write(t *testing.T, dir, name string, f media.Format, pcm []byte) {
	t.Helper()
	if err := media.WriteWAVFile(filepath.Join(dir, name), f, pcm); err != nil {
		t.Fatal(err)
	}
}

func square(f media.Format, d time.Duration) []byte {
	pcm := make([]byte, f.FrameBytes(d))
	for i := 0; i+1 < len(pcm); i += 2 {
		v := int16(math.MaxInt16)
		if (i/2/40)%2 == 1 {
			v = math.MinInt16
		}
		binary.LittleEndian.PutUint16(pcm[i:], uint16(v))
	}
	return pcm
}

func TestAnalyzeAndEvaluate(t *testing.T) {
	dir := t.TempDir()
	f := media.Default
	tone := append(media.Silence(f, 300*time.Millisecond), media.Tone(f, 440, 0.5, time.Second)...)
	write(t, dir, "output.wav", f, tone)
	write(t, dir, "silent.wav", f, media.Silence(f, time.Second))
	write(t, dir, "clipped.wav", f, square(f, 500*time.Millisecond))
	write(t, dir, "empty.wav", f, nil)
	os.WriteFile(filepath.Join(dir, "junk.wav"), []byte("nope"), 0o644)

	st := Analyze(f, tone, 0.005)
	if st.Duration != 1300*time.Millisecond || st.LeadingSilence != 300*time.Millisecond || st.ClippingRatio != 0 || st.Peak < 0.49 {
		t.Errorf("%+v", st)
	}

	cases := []struct {
		doc    string
		want   result.Outcome
		reason string
	}{
		{"audio", result.PASS, ""},
		{"audio: {min_duration: 1s, max_duration: 2s, sample_rate: 16000, channels: 1, min_rms: 0.1, max_clipping: 0.001, max_leading_silence: 500ms}", result.PASS, ""},
		{"audio: {min_duration: 2s}", result.FAIL, "< min 2s"},
		{"audio: {max_duration: 1s}", result.FAIL, "> max 1s"},
		{"audio: {sample_rate: 24000}", result.FAIL, "sample rate 16000 != 24000"},
		{"audio: {max_leading_silence: 100ms}", result.FAIL, "leading silence 300ms"},
		{"audio: {file: silent.wav, min_rms: 0.01}", result.FAIL, "silent?"},
		{"audio: {file: clipped.wav, max_clipping: 0.01}", result.FAIL, "clipping"},
		{"audio: {file: empty.wav}", result.FAIL, "no audio captured"},
		{"audio: {file: junk.wav}", result.FAIL, "undecodable"},
		{"audio: {file: missing.wav}", result.FAIL, "undecodable"},
	}
	for _, c := range cases {
		r := build(t, c.doc).Evaluate(oracle.Input{MediaDir: dir})
		if r.Outcome != c.want || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: got %s %q (measured %v) want %s %q", c.doc, r.Outcome, r.Reason, r.Measured, c.want, c.reason)
		}
	}
	if r := build(t, "audio").Evaluate(oracle.Input{}); r.Outcome != result.ERROR {
		t.Errorf("no media dir should be ERROR, got %s", r.Outcome)
	}
	for _, doc := range []string{"audio: {file: ../x.wav}", "audio: {max_clipping: 2}"} {
		var d scenario.Oracle
		yaml.Unmarshal([]byte(doc), &d)
		if _, err := New(d); err == nil {
			t.Errorf("expected error for %s", doc)
		}
	}
}
