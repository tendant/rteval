package functional

import (
	"testing"

	"github.com/tendant/rteval/core/timeline"
)

// The backend gets the user's words as the agent heard them, grouped by
// user turn even when the agent's transcript of the user arrives after
// it began to answer; the fixture's text stands in where there is none.
func TestHeardConversation(t *testing.T) {
	ev := func(name, text string) timeline.Record {
		return timeline.Record{Kind: timeline.KindEvent, Name: name, Attributes: map[string]any{"text": text}}
	}
	recs := []timeline.Record{
		ev(timeline.UserAudioStarted, "Please book a dentist appointment at 4 PM."),
		ev(timeline.ASRPartial, "Please book a dentist"),
		ev(timeline.AgentText, "Let me "),
		ev(timeline.ASRPartial, " appointment at four."), // late
		ev(timeline.AgentText, "check."),
		ev(timeline.UserAudioStarted, "Yes, please."), // not transcribed
		ev(timeline.AgentText, "Done."),
	}
	want := "User: Please book a dentist appointment at four.\nAgent: Let me check.\nUser: Yes, please.\nAgent: Done."
	if got := heardConversation(recs); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
