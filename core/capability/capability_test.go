package capability

import (
	"reflect"
	"testing"
)

func TestCheck(t *testing.T) {
	have := NewSet(AudioInput, AudioOutput, AgentRealtime)
	cases := []struct {
		name    string
		req     Requirement
		run     bool
		missing []Capability
	}{
		{"empty requirement runs", Requirement{}, true, nil},
		{"all present", Requirement{All: []Capability{AudioInput, AgentRealtime}}, true, nil},
		{"one missing", Requirement{All: []Capability{AudioInput, AgentInterruption}}, false, []Capability{AgentInterruption}},
		{"any satisfied", Requirement{Any: []Capability{AgentTools, AudioOutput}}, true, nil},
		{"any unsatisfied", Requirement{Any: []Capability{AgentTools, ASRBatch}}, false, []Capability{AgentTools, ASRBatch}},
		{"all and any", Requirement{All: []Capability{TTSBatch}, Any: []Capability{ASRBatch}}, false, []Capability{TTSBatch, ASRBatch}},
	}
	for _, c := range cases {
		d := Check(c.req, have)
		if d.Run != c.run || !reflect.DeepEqual(d.Missing, c.missing) {
			t.Errorf("%s: got %+v want run=%v missing=%v", c.name, d, c.run, c.missing)
		}
	}
}

func TestValidate(t *testing.T) {
	if err := (Requirement{All: []Capability{AudioInput}}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Requirement{Any: []Capability{"vendor.thing"}}).Validate(); err == nil {
		t.Fatal("expected unknown capability error")
	}
}

func TestSorted(t *testing.T) {
	got := NewSet(TTSBatch, AudioInput, ASRBatch).Sorted()
	want := []Capability{ASRBatch, AudioInput, TTSBatch}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}
