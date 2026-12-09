package speech

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/media"
)

// TargetVoice speaks with a TTS target from the targets file, such as
// openai-tts: any adapter that takes text and returns audio.
type TargetVoice struct {
	Adapter session.Adapter
	Target  target.Config
}

// NewTargetVoice checks that the target can speak.
func NewTargetVoice(ad session.Adapter, tgt target.Config) (*TargetVoice, error) {
	caps := session.CapabilitiesOf(ad, tgt)
	if !caps.Has(capability.TextInput) || !caps.Has(capability.AudioOutput) {
		return nil, fmt.Errorf("target %s cannot speak: adapter %s must take text and return audio (text.input, audio.output)", tgt.Name, ad.Name())
	}
	return &TargetVoice{Adapter: ad, Target: tgt}, nil
}

// ID implements Voice: the target's name and a hash of its settings, so
// changing its model or voice gives new audio. The API key is left out.
func (v *TargetVoice) ID() string {
	cfg := map[string]string{"adapter": v.Target.Adapter, "endpoint": v.Target.Endpoint}
	for k, val := range v.Target.Config {
		if k != "api_key" {
			cfg[k] = val
		}
	}
	b, _ := json.Marshal(cfg) // map keys are sorted
	sum := sha256.Sum256(b)
	return "target/" + v.Target.Name + "/" + hex.EncodeToString(sum[:6])
}

// Synthesize implements Voice: one session, the text in, the audio until
// the target says it has finished.
func (v *TargetVoice) Synthesize(ctx context.Context, text string) (media.Format, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// The voice's events are not part of the run under test.
	rec := timeline.NewRecorder(time.Now())
	sess, err := v.Adapter.Open(ctx, v.Target, rec)
	if err != nil {
		return media.Format{}, nil, err
	}
	defer sess.Close()
	if err := sess.Send(ctx, &stream.Text{Role: stream.RoleUser, Text: text, Final: true}); err != nil {
		return media.Format{}, nil, err
	}
	var f media.Format
	var pcm []byte
	for {
		select {
		case it, ok := <-sess.Receive():
			if !ok {
				if len(pcm) == 0 {
					return f, nil, fmt.Errorf("session closed without audio")
				}
				return f, pcm, nil
			}
			switch x := it.(type) {
			case *stream.Audio:
				if x.Codec != stream.CodecPCM16 {
					return f, nil, fmt.Errorf("audio is %s, want pcm16", x.Codec)
				}
				af := media.Format{SampleRate: x.SampleRate, Channels: x.Channels}
				if len(pcm) > 0 && af != f {
					return f, nil, fmt.Errorf("audio format changed mid-utterance")
				}
				f = af
				pcm = append(pcm, x.Payload...)
			case *stream.Control:
				if x.Op == stream.ControlEndOfAudio && len(pcm) > 0 {
					return f, pcm, nil
				}
			case *stream.Error:
				return f, nil, fmt.Errorf("%s: %s", x.Code, x.Message)
			}
		case <-ctx.Done():
			return f, nil, ctx.Err()
		}
	}
}
