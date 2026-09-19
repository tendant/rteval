package stream

import (
	"testing"
	"time"
)

func TestPCM16Duration(t *testing.T) {
	if d := PCM16Duration(640, 16000, 1); d != 20*time.Millisecond {
		t.Errorf("20ms frame: %v", d)
	}
	if d := PCM16Duration(32000, 16000, 1); d != time.Second {
		t.Errorf("1s: %v", d)
	}
	if d := PCM16Duration(100, 0, 1); d != 0 {
		t.Errorf("zero rate: %v", d)
	}
}

func TestMetaAccess(t *testing.T) {
	var it Item = &Audio{Meta: Meta{InteractionID: "i1"}}
	if MetaOf(it).InteractionID != "i1" || it.Kind() != KindAudio {
		t.Error("meta/kind")
	}
	e := &Error{Code: "x", Message: "boom"}
	if e.Error() != "x: boom" {
		t.Error(e.Error())
	}
}
