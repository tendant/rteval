package wire

import (
	"bytes"
	"encoding/hex"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, f := range []Frame{
		{Kind: KindAudio, ID: 7, Name: "OutputAudioRawFrame#3", Audio: []byte{1, 0, 255, 127}, SampleRate: 24000, NumChannels: 1},
		{Kind: KindText, Text: "Hello there."},
		{Kind: KindTranscription, Text: "book a table", UserID: "u1", Timestamp: "2026-12-11T00:00:00Z"},
		{Kind: KindMessage, Data: `{"label":"rtvi-ai","type":"bot-ready"}`},
		{Kind: KindInterruption},
	} {
		got, err := Decode(Encode(f))
		if err != nil {
			t.Fatalf("%v: %v", f.Kind, err)
		}
		if got.Kind != f.Kind || got.ID != f.ID || got.Name != f.Name || got.Text != f.Text || got.UserID != f.UserID ||
			got.Timestamp != f.Timestamp || !bytes.Equal(got.Audio, f.Audio) || got.SampleRate != f.SampleRate ||
			got.NumChannels != f.NumChannels || got.Data != f.Data {
			t.Errorf("round trip %v:\n got %+v\nwant %+v", f.Kind, got, f)
		}
	}
}

// TestPythonProtobufBytes decodes what Python's protobuf (the runtime
// Pipecat uses) writes for Frame(audio=AudioRawFrame(id=1, name="a",
// audio=b"\x01\x02", sample_rate=16000, num_channels=1)), so the hand
// encoding matches the generated one byte for byte.
func TestPythonProtobufBytes(t *testing.T) {
	for want, f := range map[string]Frame{
		"2a00":                   {Kind: KindInterruption},
		"22090a077b2278223a317d": {Kind: KindMessage, Data: `{"x":1}`},
	} {
		if got := hex.EncodeToString(Encode(f)); got != want {
			t.Errorf("encode %v = %s, want %s", f.Kind, got, want)
		}
	}
	b, _ := hex.DecodeString("120e08011201611a02010220807d2801")
	f, err := Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	if f.Kind != KindAudio || f.ID != 1 || f.Name != "a" || !bytes.Equal(f.Audio, []byte{1, 2}) || f.SampleRate != 16000 || f.NumChannels != 1 {
		t.Fatalf("decoded %+v", f)
	}
	if got := Encode(f); !bytes.Equal(got, b) {
		t.Errorf("encode = %x, want %x", got, b)
	}
}

func TestSkipsUnknownFields(t *testing.T) {
	// Field 9 (varint) and field 10 (fixed64) inside an audio frame, and an
	// unknown oneof member 6 at the top level.
	inner := []byte{0x48, 0x05, 0x51, 1, 2, 3, 4, 5, 6, 7, 8, 0x20, 0x80, 0x7d}
	b := append([]byte{0x12, byte(len(inner))}, inner...)
	f, err := Decode(b)
	if err != nil || f.Kind != KindAudio || f.SampleRate != 16000 {
		t.Fatalf("decoded %+v, %v", f, err)
	}
	f, err = Decode([]byte{0x32, 0x00})
	if err != nil || f.Kind != 6 {
		t.Fatalf("unknown member: %+v, %v", f, err)
	}
	if _, err := Decode([]byte{0x12, 0x10, 0x08}); err == nil {
		t.Error("truncated message decoded")
	}
}

func TestRTVI(t *testing.T) {
	f := MessageFrame(Message{Type: RTVIClientReady, ID: "c1", Data: map[string]any{"version": RTVIVersion}})
	m, ok := ParseMessage(f.Data)
	if !ok || m.Label != RTVILabel || m.Type != RTVIClientReady || m.Str("version") != RTVIVersion {
		t.Fatalf("parsed %+v %v", m, ok)
	}
	if _, ok := ParseMessage(`{"type":"something"}`); ok {
		t.Error("a message without the rtvi-ai label parsed as RTVI")
	}
}
