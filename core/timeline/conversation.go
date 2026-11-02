package timeline

import "strings"

// Turn is one side's contribution to a conversation, read from a timeline.
type Turn struct {
	Role string // "user" or "agent"
	Text string
}

// JoinAgentText joins the agent.text events in recs into one string.
// Non-final pieces are streaming fragments that may split words ("San
// Fran" + "cisco"), so they are concatenated as is; a final piece is a
// whole segment and is followed by a space. Whitespace is collapsed.
func JoinAgentText(recs []Record) string {
	var b strings.Builder
	for _, r := range recs {
		if r.Kind != KindEvent || r.Name != AgentText {
			continue
		}
		t, _ := r.Attributes["text"].(string)
		b.WriteString(t)
		if final, _ := r.Attributes["final"].(bool); final {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Conversation reads the turns of a run: each user input (user.text.sent,
// or user.audio.started with the fixture's reference text, else
// "[audio]") starts a user turn, and the agent.text that follows it until
// the next input is one agent turn. Agent turns with no text are left out.
func Conversation(recs []Record) []Turn {
	var out []Turn
	var agent []Record
	flush := func() {
		if t := JoinAgentText(agent); t != "" {
			out = append(out, Turn{Role: "agent", Text: t})
		}
		agent = nil
	}
	for _, r := range recs {
		if r.Kind != KindEvent {
			continue
		}
		switch r.Name {
		case UserTextSent, UserAudioStarted:
			flush()
			text, _ := r.Attributes["text"].(string)
			if text == "" {
				text = "[audio]"
				if r.Name == UserTextSent {
					text = "[text]"
				}
			}
			out = append(out, Turn{Role: "user", Text: text})
		case AgentText:
			agent = append(agent, r)
		}
	}
	flush()
	return out
}
