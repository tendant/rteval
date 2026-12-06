package media

import (
	"context"
	"encoding/binary"
	"math"
	"os/exec"
	"testing"
	"time"
)

func TestMuLawRoundTrip(t *testing.T) {
	// Companding error is bounded (~1-2% of full scale at the top segment)
	// and zero maps near zero.
	for _, v := range []int16{0, 1, -1, 100, -100, 1000, -1000, 12345, -12345, 32000, -32000} {
		pcm := make([]byte, 2)
		binary.LittleEndian.PutUint16(pcm, uint16(v))
		got := int16(binary.LittleEndian.Uint16(MuLawDecode(MuLawEncode(pcm))))
		tol := int16(math.Abs(float64(v))/16) + 8
		if d := got - v; d > tol || d < -tol {
			t.Errorf("%d -> %d (tolerance %d)", v, got, tol)
		}
	}
	tone := Tone(Format{SampleRate: 8000, Channels: 1}, 300, 0.5, 200*time.Millisecond)
	back := MuLawDecode(MuLawEncode(tone))
	if r1, r2 := RMS(tone), RMS(back); math.Abs(r1-r2) > 0.01 {
		t.Errorf("rms %f vs %f", r1, r2)
	}
}

func TestMixNoise(t *testing.T) {
	tone := Tone(Default, 300, 0.5, 500*time.Millisecond)
	noisy := MixNoise(tone, 10, 1)
	// SNR 10 dB: noise RMS is signal RMS / 3.16, so total RMS grows ~5%.
	if r, r0 := RMS(noisy), RMS(tone); r < r0*1.02 || r > r0*1.10 {
		t.Errorf("rms %f vs %f", r, r0)
	}
	if string(MixNoise(tone, 10, 1)) != string(noisy) {
		t.Error("not deterministic")
	}
	if string(MixNoise(tone, 10, 2)) == string(noisy) {
		t.Error("seed ignored")
	}
	if string(MixNoise(Silence(Default, 100*time.Millisecond), 10, 1)) != string(Silence(Default, 100*time.Millisecond)) {
		t.Error("silence stays silent (no reference level)")
	}
}

func TestTransformValidate(t *testing.T) {
	for _, tr := range []Transform{{SampleRate: 4000}, {Codec: "opus"}} {
		if err := tr.Validate(); err == nil {
			t.Errorf("%+v should fail", tr)
		}
	}
	if !(Transform{}).IsZero() || (Transform{Codec: "g711u"}).IsZero() {
		t.Error("IsZero")
	}
	s := 10.0
	if got := (Transform{SampleRate: 8000, Codec: "g711u", SNRDB: &s}).String(); got != "resample=8000 codec=g711u snr_db=10" {
		t.Errorf("%q", got)
	}
}

func TestApplyWithFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	tone := Tone(Default, 300, 0.5, 500*time.Millisecond)
	s := 20.0
	f, out, err := (Transform{SampleRate: 8000, Codec: "g711u", SNRDB: &s}).Apply(context.Background(), Default, tone)
	if err != nil {
		t.Fatal(err)
	}
	if f.SampleRate != 8000 {
		t.Errorf("rate %d", f.SampleRate)
	}
	if d := f.Duration(len(out)); d < 480*time.Millisecond || d > 520*time.Millisecond {
		t.Errorf("duration %v", d)
	}
	// Codec round trip at the working rate keeps the format.
	f2, out2, err := (Transform{Codec: "g711u"}).Apply(context.Background(), Default, tone)
	if err != nil || f2 != Default || len(out2) < len(tone)*9/10 {
		t.Errorf("g711u at 16k: %v %+v %d", err, f2, len(out2))
	}
}

// The noise tail continues past the fixture at the level the speech set.
func TestNoiseTail(t *testing.T) {
	tone := Tone(Default, 300, 0.5, 500*time.Millisecond)
	snr := 10.0
	tr := Transform{SNRDB: &snr, NoiseTail: 1 * time.Second}
	f, out, err := tr.Apply(context.Background(), Default, tone)
	if err != nil {
		t.Fatal(err)
	}
	n := tr.TailBytes(f)
	if n != Default.FrameBytes(time.Second) || len(out) != len(tone)+n {
		t.Fatalf("tail %d, out %d", n, len(out))
	}
	want := RMS(tone) / math.Pow(10, snr/20)
	if got := RMS(out[len(tone):]); got < want*0.9 || got > want*1.1 {
		t.Errorf("tail rms %f, want ~%f", got, want)
	}
	if (Transform{NoiseTail: time.Second}).TailBytes(Default) != 0 {
		t.Error("no tail without noise")
	}
}
