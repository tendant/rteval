package media

import (
	"bytes"
	"testing"
	"time"
)

func TestFormatMath(t *testing.T) {
	if Default.BytesPerSecond() != 32000 {
		t.Error("bps")
	}
	if Default.FrameBytes(20*time.Millisecond) != 640 {
		t.Errorf("20ms frame = %d", Default.FrameBytes(20*time.Millisecond))
	}
	if Default.Duration(640) != 20*time.Millisecond {
		t.Errorf("duration = %v", Default.Duration(640))
	}
}

func TestToneAndRMS(t *testing.T) {
	tone := Tone(Default, 440, 0.5, 100*time.Millisecond)
	if len(tone) != 3200 {
		t.Fatalf("len %d", len(tone))
	}
	r := RMS(tone)
	// RMS of a sine at amplitude A is A/sqrt(2) ~= 0.354.
	if r < 0.33 || r > 0.37 {
		t.Errorf("rms %f", r)
	}
	if RMS(Silence(Default, 50*time.Millisecond)) != 0 {
		t.Error("silence rms")
	}
	if RMS(nil) != 0 {
		t.Error("empty rms")
	}
}

func TestFrames(t *testing.T) {
	pcm := Tone(Default, 440, 0.5, 50*time.Millisecond) // 1600 bytes
	fr := Frames(Default, pcm, 20*time.Millisecond)
	if len(fr) != 3 || len(fr[0]) != 640 || len(fr[2]) != 320 {
		t.Errorf("frames %d %d %d", len(fr), len(fr[0]), len(fr[len(fr)-1]))
	}
}

func TestWAVRoundTrip(t *testing.T) {
	pcm := Tone(Default, 440, 0.5, 30*time.Millisecond)
	var buf bytes.Buffer
	if err := WriteWAV(&buf, Default, pcm); err != nil {
		t.Fatal(err)
	}
	f, got, err := ReadWAV(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if f != Default || !bytes.Equal(got, pcm) {
		t.Errorf("format %+v len %d", f, len(got))
	}
	if _, _, err := ReadWAV(bytes.NewReader([]byte("not a wav"))); err == nil {
		t.Error("expected error")
	}
}

func TestWriter(t *testing.T) {
	w := NewWriter(Default)
	w.Write([]byte{1, 2, 3, 4})
	if w.Len() != 4 {
		t.Error("len")
	}
	dir := t.TempDir()
	if err := w.Save(dir + "/out.wav"); err != nil {
		t.Fatal(err)
	}
	_, pcm, err := ReadWAVFile(dir + "/out.wav")
	if err != nil || len(pcm) != 4 {
		t.Errorf("%v %d", err, len(pcm))
	}
}
