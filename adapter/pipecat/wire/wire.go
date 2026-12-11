// Package wire encodes and decodes Pipecat's WebSocket frames: the
// protobuf messages of pipecat/frames/frames.proto, as Pipecat's
// ProtobufFrameSerializer writes them, one per binary WebSocket message.
//
//	message Frame {
//	  oneof frame {
//	    TextFrame text = 1;                   // id=1 name=2 text=3
//	    AudioRawFrame audio = 2;              // id=1 name=2 audio=3 sample_rate=4 num_channels=5 pts=6
//	    TranscriptionFrame transcription = 3; // id=1 name=2 text=3 user_id=4 timestamp=5
//	    MessageFrame message = 4;             // data=1 (JSON, e.g. an RTVI message)
//	    InterruptionFrame interruption = 5;   // id=1 name=2
//	  }
//	}
//
// The encoding is written out by hand (varints and length-delimited
// fields) to keep the dependency list to yaml and websocket. Unknown
// fields are skipped, as protobuf requires.
package wire

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Kind is which member of the Frame oneof a frame carries.
type Kind int

const (
	KindUnknown       Kind = 0
	KindText          Kind = 1
	KindAudio         Kind = 2
	KindTranscription Kind = 3
	KindMessage       Kind = 4
	KindInterruption  Kind = 5
)

func (k Kind) String() string {
	switch k {
	case KindText:
		return "text"
	case KindAudio:
		return "audio"
	case KindTranscription:
		return "transcription"
	case KindMessage:
		return "message"
	case KindInterruption:
		return "interruption"
	}
	return fmt.Sprintf("unknown(%d)", int(k))
}

// Frame is one Pipecat frame. Only the fields of its Kind are meaningful.
type Frame struct {
	Kind Kind
	ID   uint64
	Name string

	// text, transcription
	Text      string
	UserID    string
	Timestamp string

	// audio: PCM16, little-endian, interleaved
	Audio       []byte
	SampleRate  uint32
	NumChannels uint32

	// message: JSON
	Data string
}

// Protobuf wire types.
const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

// Encode serialises f as a Frame message.
func Encode(f Frame) []byte {
	var inner []byte
	switch f.Kind {
	case KindText:
		inner = appendCommon(inner, f)
		inner = appendString(inner, 3, f.Text)
	case KindAudio:
		inner = appendCommon(inner, f)
		inner = appendBytes(inner, 3, f.Audio)
		inner = appendVarintField(inner, 4, uint64(f.SampleRate))
		inner = appendVarintField(inner, 5, uint64(f.NumChannels))
	case KindTranscription:
		inner = appendCommon(inner, f)
		inner = appendString(inner, 3, f.Text)
		inner = appendString(inner, 4, f.UserID)
		inner = appendString(inner, 5, f.Timestamp)
	case KindMessage:
		inner = appendString(inner, 1, f.Data)
	case KindInterruption:
		inner = appendCommon(inner, f)
	}
	// A oneof member is written even when empty, so the kind survives.
	out := binary.AppendUvarint(nil, uint64(f.Kind)<<3|wireBytes)
	out = binary.AppendUvarint(out, uint64(len(inner)))
	return append(out, inner...)
}

func appendCommon(b []byte, f Frame) []byte {
	b = appendVarintField(b, 1, f.ID)
	return appendString(b, 2, f.Name)
}

func appendVarintField(b []byte, field int, v uint64) []byte {
	if v == 0 {
		return b // proto3: defaults are not written
	}
	b = binary.AppendUvarint(b, uint64(field)<<3|wireVarint)
	return binary.AppendUvarint(b, v)
}

func appendString(b []byte, field int, s string) []byte {
	if s == "" {
		return b
	}
	return appendBytes(b, field, []byte(s))
}

func appendBytes(b []byte, field int, v []byte) []byte {
	if len(v) == 0 {
		return b
	}
	b = binary.AppendUvarint(b, uint64(field)<<3|wireBytes)
	b = binary.AppendUvarint(b, uint64(len(v)))
	return append(b, v...)
}

// ErrTruncated is returned for a message that ends inside a field.
var ErrTruncated = errors.New("pipecat: truncated protobuf message")

// Decode parses a Frame message. A frame whose oneof member this package
// does not know decodes with Kind set to that field number and no fields.
func Decode(b []byte) (Frame, error) {
	var f Frame
	err := fields(b, func(num int, typ int, v uint64, data []byte) error {
		if typ != wireBytes {
			return nil
		}
		f.Kind = Kind(num)
		switch f.Kind {
		case KindText, KindAudio, KindTranscription, KindMessage, KindInterruption:
			return decodeInner(&f, data)
		}
		return nil
	})
	return f, err
}

func decodeInner(f *Frame, b []byte) error {
	return fields(b, func(num int, typ int, v uint64, data []byte) error {
		if f.Kind == KindMessage {
			if num == 1 && typ == wireBytes {
				f.Data = string(data)
			}
			return nil
		}
		switch {
		case num == 1 && typ == wireVarint:
			f.ID = v
		case num == 2 && typ == wireBytes:
			f.Name = string(data)
		case num == 3 && typ == wireBytes:
			if f.Kind == KindAudio {
				f.Audio = append([]byte(nil), data...)
			} else {
				f.Text = string(data)
			}
		case num == 4 && f.Kind == KindAudio && typ == wireVarint:
			f.SampleRate = uint32(v)
		case num == 4 && f.Kind == KindTranscription && typ == wireBytes:
			f.UserID = string(data)
		case num == 5 && f.Kind == KindAudio && typ == wireVarint:
			f.NumChannels = uint32(v)
		case num == 5 && f.Kind == KindTranscription && typ == wireBytes:
			f.Timestamp = string(data)
		}
		return nil
	})
}

// fields walks a protobuf message, calling fn with each field's number,
// wire type, and its varint value or bytes.
func fields(b []byte, fn func(num, typ int, v uint64, data []byte) error) error {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 {
			return ErrTruncated
		}
		b = b[n:]
		num, typ := int(key>>3), int(key&7)
		var v uint64
		var data []byte
		switch typ {
		case wireVarint:
			v, n = binary.Uvarint(b)
			if n <= 0 {
				return ErrTruncated
			}
			b = b[n:]
		case wireFixed64:
			if len(b) < 8 {
				return ErrTruncated
			}
			b = b[8:]
		case wireFixed32:
			if len(b) < 4 {
				return ErrTruncated
			}
			b = b[4:]
		case wireBytes:
			l, n := binary.Uvarint(b)
			if n <= 0 || uint64(len(b)-n) < l {
				return ErrTruncated
			}
			data = b[n : n+int(l)]
			b = b[n+int(l):]
		default:
			return fmt.Errorf("pipecat: unsupported protobuf wire type %d", typ)
		}
		if err := fn(num, typ, v, data); err != nil {
			return err
		}
	}
	return nil
}
