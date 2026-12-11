package wire

import (
	"encoding/json"
)

// RTVI is Pipecat's client/server message protocol, carried as JSON in a
// MessageFrame's data. Only the messages rteval reads or sends are named.
const (
	RTVILabel   = "rtvi-ai"
	RTVIVersion = "2.4.0"

	// client -> server
	RTVIClientReady = "client-ready"

	// server -> client
	RTVIBotReady             = "bot-ready"
	RTVIError                = "error"
	RTVIErrorResponse        = "error-response"
	RTVIUserStartedSpeaking  = "user-started-speaking"
	RTVIUserStoppedSpeaking  = "user-stopped-speaking"
	RTVIUserTranscription    = "user-transcription"
	RTVIBotOutput            = "bot-output"
	RTVIBotTranscription     = "bot-transcription" // deprecated for bot-output
	RTVIBotTTSText           = "bot-tts-text"      // deprecated for bot-output
	RTVIBotStartedSpeaking   = "bot-started-speaking"
	RTVIBotStoppedSpeaking   = "bot-stopped-speaking"
	RTVIBotLLMStarted        = "bot-llm-started"
	RTVIBotTTSStarted        = "bot-tts-started"
	RTVIBotInterrupted       = "bot-interrupted"
	RTVIFunctionCallStarted  = "llm-function-call-started"
	RTVIFunctionCall         = "llm-function-call" // deprecated
	RTVIFunctionCallStopped  = "llm-function-call-stopped"
	RTVIFunctionCallProgress = "llm-function-call-in-progress"
)

// Message is the RTVI envelope.
type Message struct {
	Label string         `json:"label"`
	Type  string         `json:"type"`
	ID    string         `json:"id,omitempty"`
	Data  map[string]any `json:"data,omitempty"`
}

// MessageFrame wraps an RTVI message in a Frame.
func MessageFrame(m Message) Frame {
	if m.Label == "" {
		m.Label = RTVILabel
	}
	b, _ := json.Marshal(m)
	return Frame{Kind: KindMessage, Data: string(b)}
}

// ParseMessage reads an RTVI message from a MessageFrame's data; ok is
// false for JSON that is not an RTVI message (other transport messages).
func ParseMessage(data string) (Message, bool) {
	var m Message
	if err := json.Unmarshal([]byte(data), &m); err != nil || m.Label != RTVILabel || m.Type == "" {
		return Message{}, false
	}
	return m, true
}

// Str returns a string field of the message's data, or "".
func (m Message) Str(key string) string {
	s, _ := m.Data[key].(string)
	return s
}

// Bool returns a boolean field of the message's data, or def when absent.
func (m Message) Bool(key string, def bool) bool {
	if b, ok := m.Data[key].(bool); ok {
		return b
	}
	return def
}
