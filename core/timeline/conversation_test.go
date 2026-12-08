package timeline

import (
	"reflect"
	"testing"
)

// An interrupted agent's text runs on behind its audio: what arrives while
// the user is still speaking is the end of the cut-off answer, not the
// start of the next (2026-12-08, GPT-Live in interruption-topic).
func TestConversationTextDuringUserSpeech(t *testing.T) {
	ev := func(name string, attrs map[string]any) Record {
		return Record{Kind: KindEvent, Name: name, Attributes: attrs}
	}
	say := func(s string) Record { return ev(AgentText, map[string]any{"text": s, "final": false}) }
	recs := []Record{
		ev(UserAudioStarted, map[string]any{"text": "Tell me about the history of San Francisco."}),
		ev(UserAudioEnded, nil),
		say(" San Fran"),
		ev(UserAudioStarted, map[string]any{"text": "Actually, make that New York instead."}),
		say("cisco grew"), say(" from a small"),
		ev(UserAudioEnded, nil),
		say(" New York"), say(" began as New Amsterdam."),
		ev(UserAudioStarted, map[string]any{"text": "Thanks."}),
		ev(UserAudioEnded, nil),
	}
	want := []Turn{
		{"user", "Tell me about the history of San Francisco."},
		{"agent", "San Francisco grew from a small"},
		{"user", "Actually, make that New York instead."},
		{"agent", "New York began as New Amsterdam."},
		{"user", "Thanks."},
	}
	if got := Conversation(recs); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	// Speaking over nothing (the first input) keeps the text where it is.
	recs = []Record{ev(UserAudioStarted, nil), say("Hello."), ev(UserAudioEnded, nil)}
	want = []Turn{{"user", "[audio]"}, {"agent", "Hello."}}
	if got := Conversation(recs); !reflect.DeepEqual(got, want) {
		t.Errorf("first input: got %q, want %q", got, want)
	}
}
