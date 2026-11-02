package functional

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// converse plays the scenario's simulated user (design §8). Each round
// waits for the agent's turn to end (agent audio quiet for the step's
// quiet, else the target's turn_quiet, else Options.TurnQuiet), joins
// the agent.text recorded during the turn, and sends the first reply whose
// phrases match. It ends cleanly on an `end` reply, on c.Until, or at
// max_turns when no Until is set. An agent turn no reply matches is a FAIL:
// the agent said something the scenario did not expect.
func (e *executor) converse(ctx context.Context, c *scenario.Converse) error {
	if e.fired == nil {
		e.fired = map[string]int{}
	}
	maxTurns := c.MaxTurns
	if maxTurns <= 0 {
		maxTurns = scenario.DefaultMaxTurns
	}
	quiet := c.Quiet.D()
	if quiet <= 0 {
		quiet = e.turnQuiet
	}
	start := e.rec.Len()
	deadline := time.Now().Add(c.Timeout.D())
	for turn := 1; turn <= maxTurns; turn++ {
		turnStart := e.inputIdx
		done, err := e.awaitTurn(ctx, c, quiet, start, deadline)
		if err != nil || done {
			return err
		}
		said := e.agentText(turnStart)
		reply := e.match(said)
		if reply == nil {
			return stepError{fmt.Errorf("turn %d: no reply matches the agent's turn %q", turn, said)}
		}
		e.fired[reply.ID]++
		e.rec.Event(timeline.UserReply, timeline.WithSession(e.sid), timeline.WithAttr("id", reply.ID),
			timeline.WithAttr("turn", turn), timeline.WithAttr("agent_text", said))
		e.opts.Logf("    turn %d: agent %q -> %s", turn, said, reply.ID)
		if reply.Say != nil {
			if err := e.say(ctx, reply.Say); err != nil {
				return err
			}
		}
		if reply.End {
			return nil
		}
	}
	if c.Until != "" && !e.seenSince(start, c.Until) {
		return stepError{fmt.Errorf("%d turns answered and %s has not occurred", maxTurns, c.Until)}
	}
	return nil
}

// awaitTurn blocks until the agent has replied since the last input and
// been quiet for quiet. It reports done when c.Until has occurred since
// the conversation began.
func (e *executor) awaitTurn(ctx context.Context, c *scenario.Converse, quiet time.Duration, start int, deadline time.Time) (done bool, err error) {
	timeout := time.NewTimer(time.Until(deadline))
	defer timeout.Stop()
	for {
		if c.Until != "" && e.seenSince(start, c.Until) {
			return true, nil
		}
		if last := e.obs.lastAudio(); last.After(e.lastInputEnd) && time.Since(last) >= quiet {
			return false, nil
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-e.obs.fatalSeen:
			return false, stepError{fmt.Errorf("target reported fatal error during the conversation: %v", e.obs.fatalError())}
		case <-timeout.C:
			return false, stepError{fmt.Errorf("conversation timed out after %s", c.Timeout)}
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
}

func (e *executor) seenSince(from int, event string) bool {
	for _, r := range e.rec.Since(from) {
		if r.Kind == timeline.KindEvent && r.Name == event {
			return true
		}
	}
	return false
}

// agentText joins the agent.text recorded since index from. Non-final
// pieces are streaming fragments that may split words ("San Fran" +
// "cisco"), so they are concatenated as is; a final piece is a whole
// segment and is followed by a space.
func (e *executor) agentText(from int) string {
	var b strings.Builder
	for _, r := range e.rec.Since(from) {
		if r.Kind != timeline.KindEvent || r.Name != timeline.AgentText {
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

// match returns the first reply that matches said and has not reached
// its max, or nil.
func (e *executor) match(said string) *scenario.Reply {
	norm := normalize(said)
	for i := range e.user.Replies {
		r := &e.user.Replies[i]
		if r.Max > 0 && e.fired[r.ID] >= r.Max {
			continue
		}
		if r.When == nil {
			return r
		}
		for _, p := range r.When.AgentSays {
			if strings.Contains(norm, normalize(p)) {
				return r
			}
		}
	}
	return nil
}

func normalize(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

// say sends a reply: audio when the target takes audio input and the reply
// has a fixture, otherwise text when the target takes text. A reply the
// target can take in neither form is a scenario/target mismatch (ERROR).
func (e *executor) say(ctx context.Context, s *scenario.Say) error {
	switch {
	case s.Audio != "" && e.caps.Has(capability.AudioInput):
		e.cursor = e.rec.Len()
		e.inputIdx = e.cursor
		err := e.sendAudio(ctx, &scenario.SendAudio{File: s.Audio, Realtime: true})
		e.lastInputEnd = time.Now()
		return err
	case s.Text != "" && e.caps.Has(capability.TextInput):
		return e.sendText(ctx, s.Text)
	}
	return fmt.Errorf("reply has no form the target accepts (audio needs audio.input, text needs text.input)")
}
