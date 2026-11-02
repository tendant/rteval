package judge

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
)

// Client is an oracle.Judge backed by a target: any adapter that takes
// text and answers with text (generic-text-http against a chat endpoint,
// or the mock's /judge). Each question is one short session.
type Client struct {
	Adapter session.Adapter
	Target  target.Config
}

// NewClient checks that the target can judge: it takes text and returns
// text.
func NewClient(ad session.Adapter, tgt target.Config) (*Client, error) {
	caps := session.CapabilitiesOf(ad, tgt)
	if !caps.Has(capability.TextInput) || !caps.Has(capability.TextOutput) {
		return nil, fmt.Errorf("judge target %s: adapter %s must take and return text (text.input, text.output)", tgt.Name, ad.Name())
	}
	return &Client{Adapter: ad, Target: tgt}, nil
}

var modelRE = regexp.MustCompile(`"model"\s*:\s*"([^"]+)"`)

// Identity implements oracle.Judge. The model comes from the target's
// model key or the "model" field of its body_template.
func (c *Client) Identity() map[string]string {
	id := map[string]string{"target": c.Target.Name}
	if m := c.Target.Config["model"]; m != "" {
		id["model"] = m
	} else if m := modelRE.FindStringSubmatch(c.Target.Config["body_template"]); m != nil {
		id["model"] = m[1]
	}
	return id
}

// Ask implements oracle.Judge.
func (c *Client) Ask(ctx context.Context, prompt string) (string, error) {
	// The judge's own events are not part of the run under test.
	rec := timeline.NewRecorder(time.Now())
	sess, err := c.Adapter.Open(ctx, c.Target, rec)
	if err != nil {
		return "", err
	}
	defer sess.Close()
	if err := sess.Send(ctx, &stream.Text{Role: stream.RoleUser, Text: prompt, Final: true}); err != nil {
		return "", err
	}
	for {
		select {
		case it, ok := <-sess.Receive():
			if !ok {
				return "", fmt.Errorf("session closed without an answer")
			}
			switch v := it.(type) {
			case *stream.Text:
				return v.Text, nil
			case *stream.Translation:
				return v.Text, nil
			case *stream.Error:
				return "", fmt.Errorf("%s: %s", v.Code, v.Message)
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}
