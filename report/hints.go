package report

import (
	"path"
	"strings"
)

// Frameworks rteval knows the turn-taking settings of, for hints.
const (
	Pipecat = "pipecat"
	LiveKit = "livekit"
)

// Framework names the agent framework behind a target, from how rteval
// connects to it: the pipecat adapter, or the bundled LiveKit bridge. ""
// when it is neither.
func Framework(adapter string, command []string) string {
	if adapter == Pipecat {
		return Pipecat
	}
	if adapter == "external" {
		for _, a := range command {
			if path.Base(a) == "livekit_bridge.py" {
				return LiveKit
			}
		}
	}
	return ""
}

// A failure family: what went wrong, whatever the test's exact name.
const (
	slowStop   = "barge-in" // the agent stopped late when interrupted
	slowAnswer = "slow"     // the agent answered late
	cutIn      = "cut-in"   // the agent answered during a pause
	yielded    = "yielded"  // the agent stopped for a backchannel or a cough
)

// families maps a scenario name prefix to its failure family.
var families = []struct{ prefix, family string }{
	{"barge-in", slowStop},
	{"interruption-topic", slowStop},
	{"basic-conversation", slowAnswer},
	{"pause-in-turn", cutIn},
	{"backchannel", yielded},
	{"noise-burst", yielded},
}

// hints are the framework settings behind each failure family, with their
// defaults as of LiveKit Agents 1.9 and Pipecat 1.18.
var hints = map[string]map[string]string{
	LiveKit: {
		slowStop: "LiveKit Agents ignore interruptions for the first 3 s the agent speaks in a session " +
			"(AgentSession aec_warmup_duration), then need 0.5 s of speech to interrupt " +
			`(turn_handling={"interruption": {"min_duration": ...}}).`,
		slowAnswer: "LiveKit Agents answer endpointing min_delay (0.5 s) after the user stops, longer when the turn " +
			`detector expects more (turn_handling={"endpointing": {"min_delay": ...}}); then STT, LLM and TTS. ` +
			"llm.started in the run's timeline is when the agent began to think.",
		cutIn: "LiveKit Agents end the turn endpointing min_delay (0.5 s) into a pause unless the turn detector " +
			`holds it: raise min_delay, or check turn_handling={"turn_detection": ...} has a turn detector model.`,
		yielded: "LiveKit Agents yield to 0.5 s of speech: raise turn_handling interruption min_duration, or set " +
			"min_words (needs STT); the adaptive interruption mode (LiveKit Cloud) tells backchannels apart.",
	},
	Pipecat: {
		slowStop: "Pipecat interrupts once VAD confirms speech (VADParams start_secs, 0.2 s) and a user turn start " +
			"strategy agrees; MinWordsUserTurnStartStrategy waits for transcribed words.",
		slowAnswer: "Pipecat ends the turn when its stop strategy decides (by default the smart turn model, " +
			"LocalSmartTurnAnalyzerV3, after VADParams stop_secs of silence, 0.2 s), then runs STT, LLM and TTS. " +
			`With rtvi: "true", vad.eot, llm.started and tts.started in the run's timeline show where the time goes.`,
		cutIn: "Pipecat ends the turn when its stop strategy decides: the default smart turn model " +
			"(LocalSmartTurnAnalyzerV3) waits through mid-sentence pauses; a stop strategy on VAD silence alone " +
			"(stop_secs, 0.2 s) cuts in. Set them in LLMUserAggregatorParams(user_turn_strategies=...).",
		yielded: "Pipecat interrupts on any speech VAD confirms (VADParams start_secs, 0.2 s): " +
			"MinWordsUserTurnStartStrategy waits for words, and VADParams confidence and min_volume filter noise.",
	},
}

// Hint says which framework settings to look at when scenario fails on a
// target running on framework; "" when there is nothing to say.
func Hint(framework, scenario string) string {
	byFamily := hints[framework]
	if byFamily == nil {
		return ""
	}
	for _, f := range families {
		if strings.HasPrefix(scenario, f.prefix) {
			return byFamily[f.family]
		}
	}
	return ""
}

// Wrap breaks text into lines of at most width runes (a longer word gets
// its own line), each starting with indent and ending with a newline.
func Wrap(text, indent string, width int) string {
	var b strings.Builder
	line := indent
	for _, word := range strings.Fields(text) {
		if line != indent && len([]rune(line))+1+len([]rune(word)) > width {
			b.WriteString(line + "\n")
			line = indent
		}
		if line != indent {
			line += " "
		}
		line += word
	}
	if line != indent {
		b.WriteString(line + "\n")
	}
	return b.String()
}
