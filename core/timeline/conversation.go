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
//
// Agent text recorded while the user is still speaking (between
// user.audio.started and user.audio.ended) belongs to the agent turn
// before it: the agent cannot be answering what it has not heard to the
// end, and an interrupted agent's text runs on behind its audio. Without
// this a judge reads the cut-off answer's last words ("…grew from a
// small") as the start of the answer to the interruption (2026-12-08).
func Conversation(recs []Record) []Turn {
	type turn struct {
		role, text string
		agent      []Record
	}
	var turns []*turn
	var cur *turn        // the agent turn being recorded, if any
	var spokenOver *turn // the agent turn the user is speaking over, if any
	for _, r := range recs {
		if r.Kind != KindEvent {
			continue
		}
		switch r.Name {
		case UserTextSent, UserAudioStarted:
			text, _ := r.Attributes["text"].(string)
			if text == "" {
				text = "[audio]"
				if r.Name == UserTextSent {
					text = "[text]"
				}
			}
			spokenOver = nil
			if r.Name == UserAudioStarted {
				spokenOver = cur
			}
			cur = nil
			turns = append(turns, &turn{role: "user", text: text})
		case UserAudioEnded:
			spokenOver = nil
		case AgentText:
			switch {
			case spokenOver != nil:
				spokenOver.agent = append(spokenOver.agent, r)
			case cur == nil:
				cur = &turn{role: "agent"}
				turns = append(turns, cur)
				fallthrough
			default:
				cur.agent = append(cur.agent, r)
			}
		}
	}
	var out []Turn
	for _, t := range turns {
		if t.role == "agent" {
			t.text = JoinAgentText(t.agent)
			if t.text == "" {
				continue
			}
		}
		out = append(out, Turn{Role: t.role, Text: t.text})
	}
	return out
}
