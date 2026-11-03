// Package stream defines the canonical items that flow through a session
// (design §12). The model is intentionally small; vendor features that do
// not map onto it belong in adapter metadata, not here.
package stream

import "time"

// Kind identifies an item family.
type Kind string

const (
	KindAudio       Kind = "audio"
	KindText        Kind = "text"
	KindTranscript  Kind = "transcript"
	KindTranslation Kind = "translation"
	KindToolCall    Kind = "tool_call"
	KindToolResult  Kind = "tool_result"
	KindControl     Kind = "control"
	KindError       Kind = "error"
)

// Item is any canonical stream item.
type Item interface {
	Kind() Kind
	meta() *Meta
}

// Meta is carried by every item.
type Meta struct {
	// InteractionID correlates items with timeline records; optional.
	InteractionID string
	// Adapter holds opaque vendor diagnostic metadata (design §13).
	Adapter map[string]any
}

func (m *Meta) meta() *Meta { return m }

// MetaOf returns the metadata of any item.
func MetaOf(it Item) *Meta { return it.meta() }

// Codec identifies an audio encoding.
type Codec string

const (
	CodecPCM16 Codec = "pcm16"
	CodecOpus  Codec = "opus"
	CodecG711U Codec = "g711u"
	CodecG711A Codec = "g711a"
)

// Audio is a chunk of audio in either direction.
type Audio struct {
	Meta
	Codec      Codec
	SampleRate int
	Channels   int
	Payload    []byte
	// Duration is the media duration of Payload when known (derivable for
	// PCM; supplied by the adapter for compressed codecs).
	Duration time.Duration
}

func (*Audio) Kind() Kind { return KindAudio }

// PCM16Duration computes the media duration of a PCM16 payload.
func PCM16Duration(n, sampleRate, channels int) time.Duration {
	if sampleRate <= 0 || channels <= 0 {
		return 0
	}
	samples := n / 2 / channels
	return time.Duration(samples) * time.Second / time.Duration(sampleRate)
}

// Role identifies who produced a piece of text (design §39 provenance).
type Role string

const (
	RoleUser     Role = "user"
	RoleAgent    Role = "agent"
	RoleSystem   Role = "system"
	RoleTool     Role = "tool"
	RoleExternal Role = "external"
)

// Text is plain text in either direction.
type Text struct {
	Meta
	Role  Role
	Text  string
	Final bool
}

func (*Text) Kind() Kind { return KindText }

// Transcript is ASR output.
type Transcript struct {
	Meta
	Text     string
	Final    bool
	Language string
}

func (*Transcript) Kind() Kind { return KindTranscript }

// Translation is translated text.
type Translation struct {
	Meta
	Text           string
	Final          bool
	SourceLanguage string
	TargetLanguage string
}

func (*Translation) Kind() Kind { return KindTranslation }

// ToolCall is a canonical tool invocation request (design §19).
type ToolCall struct {
	Meta
	ID        string
	Name      string
	Arguments map[string]any
}

func (*ToolCall) Kind() Kind { return KindToolCall }

// ToolResult is the result of a tool invocation, sent back to the target.
type ToolResult struct {
	Meta
	ID     string
	Name   string
	Result any
	Error  string
}

func (*ToolResult) Kind() Kind { return KindToolResult }

// ControlOp is a session control operation.
type ControlOp string

const (
	ControlStart      ControlOp = "start"
	ControlCommit     ControlOp = "commit"
	ControlCancel     ControlOp = "cancel"
	ControlClose      ControlOp = "close"
	ControlEndOfAudio ControlOp = "end_of_audio" // target -> runner: agent audio finished
	// ControlFlush (target -> runner): discard agent audio not yet played,
	// as a client does on barge-in. Only matters with playback: realtime.
	ControlFlush ControlOp = "flush"
)

// Control is a lifecycle signal in either direction.
type Control struct {
	Meta
	Op ControlOp
}

func (*Control) Kind() Kind { return KindControl }

// Error is an error reported by the target or the adapter.
type Error struct {
	Meta
	Code    string
	Message string
	Fatal   bool
}

func (*Error) Kind() Kind { return KindError }
func (e *Error) Error() string {
	if e.Code != "" {
		return e.Code + ": " + e.Message
	}
	return e.Message
}
