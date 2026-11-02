package external

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tendant/rteval/adapter/canonical/wire"
	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// Check is one conformance check of a bridge.
type Check struct {
	Name   string
	Status string // "ok", "warn" or "FAIL"
	Detail string
}

// Conform runs the protocol checks of docs/external-adapter.md against a
// bridge: the handshake, declared capabilities, tolerance of unknown
// messages, a reply to input, canonical event names only, and a clean
// exit on session.close. It is a quick check for bridge authors; the
// golden scenarios remain the acceptance test.
func Conform(ctx context.Context, cfg target.Config) []Check {
	var out []Check
	add := func(name, status, format string, args ...any) {
		out = append(out, Check{Name: name, Status: status, Detail: fmt.Sprintf(format, args...)})
	}
	rec := timeline.NewRecorder(time.Now())
	s, link, err := Adapter{}.open(ctx, cfg, rec)
	if err != nil {
		add("handshake", "FAIL", "%v", err)
		return out
	}
	add("handshake", "ok", "protocol %d, session %s", wire.ProtocolVersion, s.ID())
	if len(s.Offered) == 0 {
		add("capabilities", "warn", "session.started lists no capabilities; listing them lets rteval catch a targets file that declares more than the bridge offers")
	} else {
		add("capabilities", "ok", "declared %v, bridge offers %v", cfg.Capabilities, s.Offered)
	}

	if err := s.SendMessage(ctx, wire.Message{Type: "rteval.conform.unknown", Text: "bridges must ignore unknown message types"}); err != nil {
		add("unknown message", "FAIL", "send: %v", err)
	}

	caps := capability.NewSet(cfg.Capabilities...)
	what, err := provoke(ctx, s.Send, caps, s.Format())
	if err != nil {
		add("reply", "FAIL", "send %s: %v", what, err)
	} else if got, ferr := firstOutput(s.Receive(), 15*time.Second); ferr != nil {
		add("reply", "FAIL", "%v", ferr)
	} else if got == "" {
		status := "FAIL"
		if !caps.Has(capability.TextInput) {
			status = "warn" // a tone may not be speech to a real service
		}
		add("reply", status, "no agent output within 15s of %s", what)
	} else {
		add("reply", "ok", "%s after %s; bridge survived an unknown message", got, what)
	}

	var bad []string
	for _, r := range rec.Records() {
		if r.Kind == timeline.KindEvent && r.Name == timeline.Error {
			code, _ := r.Attributes["code"].(string)
			switch code {
			case "unknown_event":
				bad = append(bad, fmt.Sprintf("event %v is not canonical", r.Adapter["raw_event_type"]))
			case "bad_message":
				bad = append(bad, fmt.Sprintf("undecodable line: %v", r.Attributes["message"]))
			}
		}
	}
	if len(bad) > 0 {
		add("canonical events", "FAIL", "%s", strings.Join(bad, "; "))
	} else {
		add("canonical events", "ok", "only canonical event names, every line decoded")
	}

	s.Close()
	if link.exitedCleanly() {
		add("close", "ok", "exited with status 0 after session.close")
	} else {
		add("close", "FAIL", "did not exit with status 0 within 2s of session.close (killed)")
	}
	return out
}

// provoke sends the input the bridge should answer: text if it takes
// text, else a second of tone followed by a commit.
func provoke(ctx context.Context, send func(context.Context, stream.Item) error, caps capability.Set, f media.Format) (string, error) {
	if caps.Has(capability.TextInput) {
		return "input.text", send(ctx, &stream.Text{Role: stream.RoleUser, Text: "Hello, this is a conformance check.", Final: true})
	}
	if !caps.Has(capability.AudioInput) {
		return "nothing (neither text.input nor audio.input)", nil
	}
	frame := media.Tone(f, 300, 0.5, 20*time.Millisecond)
	for i := 0; i < 50; i++ {
		if err := send(ctx, &stream.Audio{Codec: stream.CodecPCM16, SampleRate: f.SampleRate, Channels: f.Channels, Payload: frame, Duration: 20 * time.Millisecond}); err != nil {
			return "audio", err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return "1s of audio and input.commit", send(ctx, &stream.Control{Op: stream.ControlCommit})
}

// firstOutput waits for the first agent output: audio, agent text or a
// transcript. A fatal error is returned as an error.
func firstOutput(items <-chan stream.Item, wait time.Duration) (string, error) {
	deadline := time.After(wait)
	for {
		select {
		case it, ok := <-items:
			if !ok {
				return "", fmt.Errorf("session ended before any output")
			}
			switch v := it.(type) {
			case *stream.Audio:
				return "agent audio", nil
			case *stream.Text:
				return fmt.Sprintf("agent text %q", v.Text), nil
			case *stream.Error:
				if v.Fatal {
					return "", fmt.Errorf("fatal error from the bridge: %s: %s", v.Code, v.Message)
				}
			}
		case <-deadline:
			return "", nil
		}
	}
}
