// Package wire holds the subset of Zoom's Voice Agent live-session
// WebSocket protocol that the adapter and the in-repo imitation
// (testtarget.ZoomServer) use.
//
// Source: developers.zoom.us/docs/ai-services/voice-agent/live-mode/, as
// of 2026-11. Every message is a JSON text frame; audio is base64 PCM16
// inside messages. Server events arrive in an envelope {"type","payload"}
// whose payload is the event; the docs read `envelope.payload ?? envelope`,
// so a bare event is accepted too. Unlike GPT-Live the protocol reports
// user speech start/stop (server VAD and turn detection) and a response
// lifecycle, and the client cancels and truncates on barge-in.
package wire

import (
	"encoding/json"
	"fmt"
)

// Endpoint is the production WebSocket URL.
const Endpoint = "wss://api.zoom.us/v2/ws/aiservices/voice-agent/live"

// Subprotocol is the WebSocket subprotocol the upgrade must offer.
const Subprotocol = "voice-agent.zoom.v2"

// OutputRate is the only output sample rate the service supports.
const OutputRate = 16000

// Client event types.
const (
	SessionUpdate      = "session.update"
	InputAudioAppend   = "input_audio_buffer.append"
	ResponseCreate     = "response.create"
	ResponseCancel     = "response.cancel"
	ItemTruncate       = "conversation.item.truncate"
	ConversationCreate = "conversation.item.create"
)

// Server event types.
const (
	SessionCreated        = "session.created"
	SessionUpdated        = "session.updated"
	SpeechStarted         = "input_audio_buffer.speech_started"
	SpeechStopped         = "input_audio_buffer.speech_stopped"
	InputTranscript       = "conversation.item.input_audio_transcription.completed"
	ResponseCreated       = "response.created"
	OutputItemAdded       = "response.output_item.added"
	OutputAudioDelta      = "response.output_audio.delta"
	OutputAudioDone       = "response.output_audio.done"
	OutputTranscriptDelta = "response.output_audio_transcript.delta"
	FunctionCallDone      = "response.function_call_arguments.done"
	ResponseDone          = "response.done"
	Error                 = "error"
)

// Acknowledgements the service sends that carry nothing canonical. Not in
// the docs; seen on the real service, 2026-11-03.
var Acks = map[string]bool{
	"input_audio_buffer.committed":          true,
	"conversation.item.added":               true,
	"conversation.item.done":                true,
	"response.content_part.added":           true,
	"response.content_part.done":            true,
	"response.output_audio_transcript.done": true,
	"response.output_item.done":             true,
	"conversation.item.truncated":           true,
	// Seen around tool calls (2026-12-05): the streamed arguments (the
	// call is taken whole from function_call_arguments.done) and the
	// acknowledgement of a function_call_output.
	"response.function_call_arguments.delta": true,
	"conversation.item.created":              true,
}

// Response statuses carried by response.done.
const (
	StatusCompleted  = "completed"
	StatusCancelled  = "cancelled"
	StatusFailed     = "failed"
	StatusIncomplete = "incomplete"
)

// Event is every message in either direction; fields are populated per
// Type.
type Event struct {
	Type    string `json:"type"`
	EventID string `json:"event_id,omitempty"`

	Session *Session `json:"session,omitempty"` // session.update / created / updated

	Audio string `json:"audio,omitempty"` // input_audio_buffer.append
	Delta string `json:"delta,omitempty"` // output audio (base64) / transcript text

	Transcript string `json:"transcript,omitempty"` // input transcription completed

	ResponseID   string    `json:"response_id,omitempty"`
	ItemID       string    `json:"item_id,omitempty"`
	OutputIndex  *int      `json:"output_index,omitempty"`
	ContentIndex *int      `json:"content_index,omitempty"`
	AudioEndMs   *int      `json:"audio_end_ms,omitempty"` // truncate
	AudioStartMs *int      `json:"audio_start_ms,omitempty"`
	Response     *Response `json:"response,omitempty"` // response.created / done
	Item         *Item     `json:"item,omitempty"`     // output_item.added / item.create

	// response.function_call_arguments.done
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`

	Error *ErrorBody `json:"error,omitempty"`
}

// Session is the configuration in session.update and its echo.
type Session struct {
	ID     string  `json:"id,omitempty"`
	Listen *Listen `json:"listen,omitempty"`
	Think  *Think  `json:"think,omitempty"`
	Speak  *Speak  `json:"speak,omitempty"`
}

// Listen configures input audio and transcription.
type Listen struct {
	Format *Format `json:"format,omitempty"`
}

// Think configures the model, instructions and tools.
type Think struct {
	Provider     *Provider  `json:"provider,omitempty"`
	Instructions string     `json:"instructions,omitempty"`
	Tools        []Tool     `json:"tools,omitempty"`
	ToolChoice   string     `json:"tool_choice,omitempty"`
	Reasoning    *Reasoning `json:"reasoning,omitempty"`
}

// Provider selects the model. Headers carry a bring-your-own key and are
// never echoed back.
type Provider struct {
	Type    string            `json:"type,omitempty"`
	Model   string            `json:"model,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Reasoning sets the reasoning effort.
type Reasoning struct {
	Effort string `json:"effort,omitempty"`
}

// Speak configures output audio and voice.
type Speak struct {
	Format *Format `json:"format,omitempty"`
	Voice  string  `json:"voice,omitempty"`
}

// Format is {"type":"pcm16","rate":16000}.
type Format struct {
	Type string `json:"type,omitempty"`
	Rate int    `json:"rate,omitempty"`
}

// Tool is a function definition.
type Tool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

// Response is the response object of response.created / response.done.
type Response struct {
	ID     string `json:"id,omitempty"`
	Status string `json:"status,omitempty"`
}

// Item is a conversation item: an output item, or a function result the
// client adds.
type Item struct {
	ID     string `json:"id,omitempty"`
	Type   string `json:"type,omitempty"` // e.g. function_call_output
	CallID string `json:"call_id,omitempty"`
	Output string `json:"output,omitempty"` // JSON string
}

// ErrorBody is the payload of an error event. Type is
// invalid_request_error (recoverable) or server_error.
type ErrorBody struct {
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// Encode marshals a client event (no envelope).
func Encode(e Event) []byte {
	b, _ := json.Marshal(e)
	return b
}

// EncodeServer marshals a server event in its envelope.
func EncodeServer(e Event) []byte {
	b, _ := json.Marshal(struct {
		Type    string `json:"type"`
		Payload Event  `json:"payload"`
	}{e.Type, e})
	return b
}

// Decode unmarshals a message: the payload of an envelope if it has one,
// else the message itself. A payload without its own type takes the
// envelope's.
func Decode(b []byte) (Event, error) {
	var env struct {
		Type    string          `json:"type"`
		Payload json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal(b, &env); err != nil {
		return Event{}, err
	}
	var e Event
	src := b
	if len(env.Payload) > 0 && string(env.Payload) != "null" {
		src = env.Payload
	}
	if err := json.Unmarshal(src, &e); err != nil {
		return Event{}, fmt.Errorf("payload: %w", err)
	}
	if e.Type == "" {
		e.Type = env.Type
	}
	return e, nil
}
