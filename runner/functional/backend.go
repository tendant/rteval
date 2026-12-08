package functional

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/transport/http"
)

// A backend answers an agent that does not call tools itself but
// delegates (GPT-Live: session.delegation.created, a request with no name
// and no arguments; benchmark B4b). The runner plays the backend, as
// Artificial Analysis does for τ-Voice: an LLM given the scenario's
// policy, its tools and the conversation as the agent heard it makes the
// tool calls against the scenario's world, and its last answer goes back
// to the agent as commentary to say aloud. Its calls are recorded and
// scored like a direct agent's.
//
// A target turns it on with a chat completions endpoint:
//
//	config:
//	  backend_url: https://api.openai.com/v1/chat/completions
//	  backend_model: gpt-4o-mini
//	  backend_api_key: ${OPENAI_API_KEY}
type backend struct {
	url, model, key string
	instructions    string
	tools           []session.ToolDecl
	world           *world
	rec             *timeline.Recorder
	sid             string
	sess            session.Session
	logPath         string // the backend's exchanges, one JSON per line

	mu sync.Mutex // one delegation at a time

	// busy counts delegations in progress; answered is when the last
	// answer was sent (unix ns). While the backend works the agent is
	// silent, waiting: that silence does not end its turn (agentQuiet).
	busy     atomic.Int32
	answered atomic.Int64
	// answerAt is the timeline length just before the last answer's
	// delegation.answered record, plus one (zero: no answer yet).
	answerAt atomic.Int64
	answerID atomic.Value // string: the last answered delegation
}

// answerSpeakWait bounds how long a turn waits for the agent to start
// saying a backend answer. GPT-Live may finish its filler ("Okay, looking
// at New York instead.") and fall quiet for over 1.5 s before it says the
// answer (2026-12-08); it may also never say one the user has moved on
// from.
const answerSpeakWait = 5 * time.Second

// unspoken reports whether the backend's last answer went to the agent
// less than answerSpeakWait ago and the agent has not started a new
// stretch of speech since. Agent text does not count: the filler's text
// may still be arriving when the answer is sent.
func (b *backend) unspoken() bool {
	if b == nil {
		return false
	}
	at := b.answerAt.Load()
	if at == 0 || time.Since(time.Unix(0, b.answered.Load())) >= answerSpeakWait {
		return false
	}
	id, _ := b.answerID.Load().(string)
	seen := false
	for _, r := range b.rec.Since(int(at - 1)) {
		if r.Kind != timeline.KindEvent {
			continue
		}
		if !seen {
			seen = r.Name == timeline.DelegationAnswered && r.Attributes["id"] == id
			continue
		}
		if r.Name == timeline.AgentAudioStarted {
			return false
		}
	}
	return true
}

// idleSince reports whether no delegation is in progress, and when the
// last answer went to the agent (zero if none). A nil backend is idle.
func (b *backend) idleSince() (bool, time.Time) {
	if b == nil {
		return true, time.Time{}
	}
	if b.busy.Load() > 0 {
		return false, time.Time{}
	}
	if ns := b.answered.Load(); ns != 0 {
		return true, time.Unix(0, ns)
	}
	return true, time.Time{}
}

// DelegationTool is the name an adapter gives a delegation request.
const DelegationTool = "delegation"

// maxBackendSteps bounds the tool-calling loop of one delegation.
const maxBackendSteps = 4

const backendPrompt = `You are the backend of a voice agent. The agent is on a call and has handed the request to you; the conversation so far is below, the user's words as the agent heard them. Do what the user asked using your tools, following the policy. Then answer with one or two short sentences for the agent to say to the user: what you did, or what you still need from them. Never claim a result a tool did not give.`

func newBackend(tgt target.Config, sc *scenario.Scenario, w *world, rec *timeline.Recorder, sid string, sess session.Session, logPath string) *backend {
	url := tgt.Config["backend_url"]
	if url == "" {
		return nil
	}
	model := tgt.Config["backend_model"]
	if model == "" {
		model = "gpt-4o-mini"
	}
	return &backend{url: url, model: model, key: tgt.Config["backend_api_key"], instructions: sc.Instructions,
		tools: toolDecls(sc), world: w, rec: rec, sid: sid, sess: sess, logPath: logPath}
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []chatCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type chatCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// delegate answers one delegation: the tool loop, then the commentary.
func (b *backend) delegate(ctx context.Context, call *stream.ToolCall) {
	b.busy.Add(1)
	defer b.busy.Add(-1)
	b.mu.Lock()
	defer b.mu.Unlock()
	defer func() { b.answered.Store(time.Now().UnixNano()) }()
	answer, err := b.loop(ctx, call.ID)
	res := &stream.ToolResult{ID: call.ID, Name: call.Name, Result: answer}
	if err != nil {
		b.rec.Event(timeline.Error, timeline.WithSession(b.sid), timeline.WithAttr("code", "backend"),
			timeline.WithAttr("message", err.Error()))
		res = &stream.ToolResult{ID: call.ID, Name: call.Name, Error: "The backend failed; tell the user to try again later."}
	}
	if err := b.sess.Send(ctx, res); err != nil {
		if ctx.Err() == nil {
			b.rec.Event(timeline.Error, timeline.WithSession(b.sid), timeline.WithAttr("code", "backend"),
				timeline.WithAttr("message", "send answer: "+err.Error()))
		}
		return
	}
	// Other records may land between Len and Event; unspoken scans from
	// here for this record.
	at := b.rec.Len()
	b.answerID.Store(call.ID)
	b.rec.Event(timeline.DelegationAnswered, timeline.WithSession(b.sid), timeline.WithAttr("id", call.ID))
	b.answered.Store(time.Now().UnixNano())
	b.answerAt.Store(int64(at + 1))
}

func (b *backend) loop(ctx context.Context, delegationID string) (string, error) {
	system := backendPrompt
	if b.instructions != "" {
		system += "\n\nPolicy: " + b.instructions
	}
	msgs := []chatMessage{{Role: "system", Content: system}, {Role: "user", Content: heardConversation(b.rec.Records())}}
	byName := map[string]string{}
	var tools []map[string]any
	for _, t := range b.tools {
		fn := session.FunctionName(t.Name)
		byName[fn] = t.Name
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
			"name": fn, "description": session.FunctionDescription(t), "parameters": session.FunctionParameters(t)}})
	}
	for step := 0; step < maxBackendSteps; step++ {
		reply, err := b.complete(ctx, msgs, tools)
		if err != nil {
			return "", err
		}
		if len(reply.ToolCalls) == 0 {
			return strings.TrimSpace(reply.Content), nil
		}
		msgs = append(msgs, reply)
		for _, tc := range reply.ToolCalls {
			name := byName[tc.Function.Name]
			if name == "" {
				name = tc.Function.Name
			}
			args := map[string]any{}
			if tc.Function.Arguments != "" {
				if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
					return "", fmt.Errorf("tool %s: arguments are not JSON: %w", name, err)
				}
			}
			call := &stream.ToolCall{ID: tc.ID, Name: name, Arguments: args}
			b.rec.Event(timeline.ToolRequested, timeline.WithSession(b.sid), timeline.WithAttr("name", name),
				timeline.WithAttr("id", tc.ID), timeline.WithAttr("arguments", args), timeline.WithAttr("delegation", delegationID))
			res, opts, ok := b.world.run(ctx, call)
			if !ok {
				return "", ctx.Err()
			}
			b.world.finish(res, opts)
			out := res.Result
			if res.Error != "" {
				out = map[string]any{"error": res.Error}
			}
			content, _ := json.Marshal(out)
			msgs = append(msgs, chatMessage{Role: "tool", ToolCallID: tc.ID, Content: string(content)})
		}
	}
	return "", fmt.Errorf("no answer after %d tool rounds", maxBackendSteps)
}

func (b *backend) complete(ctx context.Context, msgs []chatMessage, tools []map[string]any) (chatMessage, error) {
	body := map[string]any{"model": b.model, "messages": msgs, "temperature": 0}
	if len(tools) > 0 {
		body["tools"], body["tool_choice"] = tools, "auto"
	}
	data, err := json.Marshal(body)
	if err != nil {
		return chatMessage{}, err
	}
	req := http.Request{Method: "POST", URL: b.url, ContentType: "application/json", Body: data, Header: map[string][]string{}}
	if b.key != "" {
		req.Header["Authorization"] = []string{"Bearer " + b.key}
	}
	resp, err := (&http.Client{}).Do(ctx, req)
	if err != nil {
		return chatMessage{}, fmt.Errorf("backend %s: %w", b.url, err)
	}
	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil || len(out.Choices) == 0 {
		return chatMessage{}, fmt.Errorf("backend %s: unexpected answer %.200s", b.url, resp.Body)
	}
	b.log(msgs, out.Choices[0].Message)
	return out.Choices[0].Message, nil
}

// log appends one exchange to the run's backend log, for reading what the
// backend was told and what it did.
func (b *backend) log(msgs []chatMessage, reply chatMessage) {
	if b.logPath == "" {
		return
	}
	line, _ := json.Marshal(map[string]any{"model": b.model, "messages": msgs, "reply": reply})
	f, err := os.OpenFile(b.logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	f.Write(append(line, '\n'))
}

// heardConversation is the conversation so far as the agent heard it,
// one entry per user turn (from each user.audio.started or
// user.text.sent to the next): the user's words from the agent's own
// transcript of them (asr.partial, which may arrive after the agent has
// begun to answer) where it gives one, else the fixture's reference
// text, then what the agent said.
func heardConversation(recs []timeline.Record) string {
	type turn struct{ ref, heard, agent strings.Builder }
	var turns []*turn
	cur := &turn{}
	for _, r := range recs {
		if r.Kind != timeline.KindEvent {
			continue
		}
		t, _ := r.Attributes["text"].(string)
		switch r.Name {
		case timeline.UserAudioStarted, timeline.UserTextSent:
			cur = &turn{}
			turns = append(turns, cur)
			cur.ref.WriteString(t)
		case timeline.ASRPartial:
			cur.heard.WriteString(t)
		case timeline.AgentText:
			cur.agent.WriteString(t)
		}
	}
	var b strings.Builder
	words := func(sb *strings.Builder) string { return strings.Join(strings.Fields(sb.String()), " ") }
	for _, t := range turns {
		u := words(&t.heard)
		if u == "" {
			u = words(&t.ref)
		}
		if u != "" {
			fmt.Fprintf(&b, "User: %s\n", u)
		}
		if a := words(&t.agent); a != "" {
			fmt.Fprintf(&b, "Agent: %s\n", a)
		}
	}
	return strings.TrimSpace(b.String())
}
