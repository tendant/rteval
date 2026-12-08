package testtarget

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config tunes the mock's behaviour. Every field can be overridden per
// connection through URL query parameters (see FromQuery) so one server can
// back several targets in a targets file, e.g.
//
//	endpoint: ws://localhost:9000/?stop_latency=500ms
type Config struct {
	// VADThreshold is the RMS level above which a frame counts as speech.
	VADThreshold float64
	// VADSilence is how long after the last speech frame EOT is declared.
	VADSilence time.Duration
	// ResponseDelay is EOT -> first agent audio frame.
	ResponseDelay time.Duration
	// ResponseDuration is how much agent audio a response contains.
	ResponseDuration time.Duration
	// StopLatency is user speech detected during a response -> audio stops.
	StopLatency time.Duration
	// MinBargeIn, if non-zero, is how long user speech during a response
	// must last before the agent yields: shorter sounds ("uh-huh", a
	// cough) are ignored, the response plays on and no new turn starts.
	// Zero yields to any speech (the default, and a backchannel FAIL).
	MinBargeIn time.Duration
	// Delegate makes the GPT-Live imitation delegate before each answer
	// (session.delegation.created) and wait for the client's commentary.
	Delegate bool
	// AnswerDelay is how long the agent stays quiet after a tool result
	// (a delegation's answer) before it responds, as GPT-Live may after
	// its filler.
	AnswerDelay time.Duration
	// FrameInterval paces agent audio output.
	FrameInterval time.Duration
	// ToneHz is the frequency of the synthesised agent audio.
	ToneHz float64
	// ErrorAfter, if non-zero, makes the mock send a fatal error and close
	// the session that long after it starts. Exercises the no_error oracle
	// and fatal-error handling in the runner.
	ErrorAfter time.Duration

	// ToolMode decides what the agent does with the tools the client
	// offers at each end of turn (design §19, §40):
	//   "call"    call the first offered tool once, wait for the result,
	//             then respond (default; a no-op when no tools are offered)
	//   "retry"   like call, but re-issue the call if no result arrives
	//             within ToolTimeout (the duplicate-action bug)
	//   "confirm" a dialogue: read the first offered tool's arguments back
	//             as a question, apply "change <key> to <value>"
	//             corrections, call the tool on "yes", drop it on "no".
	//             Understands text input only.
	//   ""        never call a tool ("none" in query parameters)
	ToolMode string
	// IgnoreCorrections makes confirm mode acknowledge corrections without
	// applying them (the ignored-correction bug).
	IgnoreCorrections bool
	// ToolTimeout is how long the agent waits for a tool result before
	// giving up (or retrying in "retry" mode).
	ToolTimeout time.Duration
	// Burst > 1 sends agent audio that many times faster than real time,
	// as services that leave playback to the client do (query "burst").
	Burst float64
}

// DefaultConfig is a well-behaved live agent.
func DefaultConfig() Config {
	return Config{
		VADThreshold:     0.02,
		VADSilence:       300 * time.Millisecond,
		ResponseDelay:    150 * time.Millisecond,
		ResponseDuration: 3 * time.Second,
		StopLatency:      80 * time.Millisecond,
		FrameInterval:    20 * time.Millisecond,
		ToneHz:           660,
		ToolMode:         "call",
		ToolTimeout:      2 * time.Second,
	}
}

// FromQuery overrides fields from URL query parameters. Keys are the
// snake_case field names: vad_threshold, vad_silence, response_delay,
// response_duration, stop_latency, min_barge_in, frame_interval, tone_hz,
// error_after.
func (c Config) FromQuery(q url.Values) (Config, error) {
	dur := func(key string, dst *time.Duration) error {
		if v := q.Get(key); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			*dst = d
		}
		return nil
	}
	for key, dst := range map[string]*time.Duration{
		"vad_silence":       &c.VADSilence,
		"response_delay":    &c.ResponseDelay,
		"response_duration": &c.ResponseDuration,
		"stop_latency":      &c.StopLatency,
		"min_barge_in":      &c.MinBargeIn,
		"frame_interval":    &c.FrameInterval,
		"error_after":       &c.ErrorAfter,
		"tool_timeout":      &c.ToolTimeout,
		"answer_delay":      &c.AnswerDelay,
	} {
		if err := dur(key, dst); err != nil {
			return c, err
		}
	}
	if v := q.Get("vad_threshold"); v != "" {
		if _, err := fmt.Sscanf(v, "%g", &c.VADThreshold); err != nil {
			return c, fmt.Errorf("vad_threshold: %w", err)
		}
	}
	if v := q.Get("tool_mode"); v != "" {
		switch v {
		case "call", "retry", "confirm", "none":
			c.ToolMode = strings.TrimSuffix(v, "none")
		default:
			return c, fmt.Errorf("tool_mode: unknown %q (call|retry|confirm|none)", v)
		}
	}
	if v := q.Get("delegate"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("delegate: %w", err)
		}
		c.Delegate = b
	}
	if v := q.Get("ignore_corrections"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return c, fmt.Errorf("ignore_corrections: %w", err)
		}
		c.IgnoreCorrections = b
	}
	if v := q.Get("burst"); v != "" {
		if _, err := fmt.Sscanf(v, "%g", &c.Burst); err != nil || c.Burst < 0 {
			return c, fmt.Errorf("burst: want a factor >= 1, got %q", v)
		}
	}
	if v := q.Get("tone_hz"); v != "" {
		if _, err := fmt.Sscanf(v, "%g", &c.ToneHz); err != nil {
			return c, fmt.Errorf("tone_hz: %w", err)
		}
	}
	return c, nil
}
