package testtarget

import (
	"fmt"
	"net/url"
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
	// FrameInterval paces agent audio output.
	FrameInterval time.Duration
	// ToneHz is the frequency of the synthesised agent audio.
	ToneHz float64
	// ErrorOnCommit, if set, makes the mock respond to input.commit with a
	// fatal error. Used to exercise the no_error oracle.
	ErrorOnCommit bool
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
	}
}

// FromQuery overrides fields from URL query parameters. Keys are the
// snake_case field names: vad_threshold, vad_silence, response_delay,
// response_duration, stop_latency, frame_interval, tone_hz, error_on_commit.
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
		"frame_interval":    &c.FrameInterval,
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
	if v := q.Get("tone_hz"); v != "" {
		if _, err := fmt.Sscanf(v, "%g", &c.ToneHz); err != nil {
			return c, fmt.Errorf("tone_hz: %w", err)
		}
	}
	if v := q.Get("error_on_commit"); v != "" {
		c.ErrorOnCommit = v == "1" || v == "true"
	}
	return c, nil
}
