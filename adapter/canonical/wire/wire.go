// Package wire defines the reference realtime protocol spoken by the
// in-repo mock target (testtarget) and consumed by adapter/canonical.
//
// It is deliberately close to the canonical model so the adapter is thin,
// but it is still a *wire* protocol: control and events are JSON text
// frames, audio is raw PCM16 binary frames. Nothing in core imports it.
package wire

import "encoding/json"

// ProtocolVersion is the version of this protocol. session.start carries
// it and session.started echoes it; an external bridge must (design §11,
// docs/external-adapter.md).
const ProtocolVersion = 1

// Audio is the message type that carries PCM16 as base64 where the link
// has no binary frames (the stdio link of an external bridge). Over
// WebSocket, audio is a binary frame instead.
const Audio = "audio"

// Client -> server message types.
const (
	SessionStart   = "session.start"
	InputText      = "input.text"
	InputCommit    = "input.commit"
	ResponseCancel = "response.cancel"
	SessionClose   = "session.close"
	ToolResult     = "tool.result" // answer to a tool.call
)

// Server -> client message types.
const (
	SessionStarted = "session.started"
	Event          = "event"
	Transcript     = "transcript"
	AgentText      = "agent.text" // what the agent says, as text
	AudioEnd       = "audio.end"
	Error          = "error"
	ToolCall       = "tool.call" // the agent asks the client to run a tool
)

// Tool is a tool the client offers the agent, with example arguments the
// mock agent uses when it calls it.
type Tool struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments,omitempty"`
}

// AudioFormat is negotiated at session start.
type AudioFormat struct {
	Codec      string `json:"codec"` // "pcm16"
	SampleRate int    `json:"sample_rate"`
	Channels   int    `json:"channels"`
}

// Message is the envelope for every text frame. Fields are populated per
// Type; unused ones are omitted.
type Message struct {
	Type string `json:"type"`
	// Protocol is the protocol version (session.start, session.started).
	Protocol int `json:"protocol,omitempty"`

	// session.start / session.started
	Audio     *AudioFormat `json:"audio,omitempty"`
	SessionID string       `json:"session_id,omitempty"`
	Tools     []Tool       `json:"tools,omitempty"` // tools the client offers
	// Config is the target's config, given to an external bridge at
	// session.start (credentials included: the bridge needs them).
	Config map[string]string `json:"config,omitempty"`
	// Capabilities, in session.started, are what the bridge offers.
	Capabilities []string `json:"capabilities,omitempty"`

	// audio (stdio links only): PCM16 in the negotiated format, base64.
	Data []byte `json:"data,omitempty"`

	// tool.call / tool.result
	CallID    string         `json:"call_id,omitempty"`
	Arguments map[string]any `json:"arguments,omitempty"`
	Result    any            `json:"result,omitempty"`
	ErrorText string         `json:"error,omitempty"`

	// event
	Name       string         `json:"name,omitempty"`
	ID         string         `json:"id,omitempty"`
	Attributes map[string]any `json:"attributes,omitempty"`

	// input.text / transcript / agent.text
	Text  string `json:"text,omitempty"`
	Final bool   `json:"final,omitempty"`

	// error
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Fatal   bool   `json:"fatal,omitempty"`
}

// Encode marshals a message.
func Encode(m Message) []byte {
	b, _ := json.Marshal(m)
	return b
}

// Decode unmarshals a message.
func Decode(b []byte) (Message, error) {
	var m Message
	err := json.Unmarshal(b, &m)
	return m, err
}
