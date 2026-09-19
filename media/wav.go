package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

// ReadWAV parses a PCM16 RIFF/WAVE file. Only uncompressed 16-bit PCM is
// supported; convert anything else with ffmpeg first.
func ReadWAV(r io.Reader) (Format, []byte, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return Format{}, nil, err
	}
	if len(b) < 12 || string(b[0:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return Format{}, nil, fmt.Errorf("wav: not a RIFF/WAVE file")
	}
	var f Format
	var bits uint16
	var fmtSeen bool
	p := 12
	for p+8 <= len(b) {
		id := string(b[p : p+4])
		size := int(binary.LittleEndian.Uint32(b[p+4:]))
		body := p + 8
		if body+size > len(b) {
			size = len(b) - body
		}
		switch id {
		case "fmt ":
			if size < 16 {
				return Format{}, nil, fmt.Errorf("wav: short fmt chunk")
			}
			if tag := binary.LittleEndian.Uint16(b[body:]); tag != 1 {
				return Format{}, nil, fmt.Errorf("wav: unsupported format tag %d (only PCM=1)", tag)
			}
			f.Channels = int(binary.LittleEndian.Uint16(b[body+2:]))
			f.SampleRate = int(binary.LittleEndian.Uint32(b[body+4:]))
			bits = binary.LittleEndian.Uint16(b[body+14:])
			fmtSeen = true
		case "data":
			if !fmtSeen {
				return Format{}, nil, fmt.Errorf("wav: data before fmt")
			}
			if bits != 16 {
				return Format{}, nil, fmt.Errorf("wav: unsupported bit depth %d (only 16)", bits)
			}
			return f, b[body : body+size], nil
		}
		p = body + size + size%2
	}
	return Format{}, nil, fmt.Errorf("wav: no data chunk")
}

// ReadWAVFile reads a WAV from disk.
func ReadWAVFile(path string) (Format, []byte, error) {
	fh, err := os.Open(path)
	if err != nil {
		return Format{}, nil, err
	}
	defer fh.Close()
	return ReadWAV(fh)
}

// WriteWAV writes PCM16 as a canonical 44-byte-header WAV.
func WriteWAV(w io.Writer, f Format, pcm []byte) error {
	var h bytes.Buffer
	put32 := func(v uint32) { binary.Write(&h, binary.LittleEndian, v) }
	put16 := func(v uint16) { binary.Write(&h, binary.LittleEndian, v) }
	h.WriteString("RIFF")
	put32(uint32(36 + len(pcm)))
	h.WriteString("WAVE")
	h.WriteString("fmt ")
	put32(16)
	put16(1)
	put16(uint16(f.Channels))
	put32(uint32(f.SampleRate))
	put32(uint32(f.BytesPerSecond()))
	put16(uint16(f.Channels * 2))
	put16(16)
	h.WriteString("data")
	put32(uint32(len(pcm)))
	if _, err := w.Write(h.Bytes()); err != nil {
		return err
	}
	_, err := w.Write(pcm)
	return err
}

// WriteWAVFile writes a WAV to disk.
func WriteWAVFile(path string, f Format, pcm []byte) error {
	fh, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := WriteWAV(fh, f, pcm); err != nil {
		fh.Close()
		return err
	}
	return fh.Close()
}

// Writer accumulates PCM and writes a WAV on Close. It is used to capture
// streamed agent audio into an artifact.
type Writer struct {
	f   Format
	buf bytes.Buffer
}

// NewWriter creates a capture writer.
func NewWriter(f Format) *Writer { return &Writer{f: f} }

// Write appends PCM.
func (w *Writer) Write(pcm []byte) { w.buf.Write(pcm) }

// Len returns bytes captured so far.
func (w *Writer) Len() int { return w.buf.Len() }

// Bytes returns the captured PCM.
func (w *Writer) Bytes() []byte { return w.buf.Bytes() }

// Save writes the captured audio to path. It is safe to call with nothing
// captured; an empty WAV is written.
func (w *Writer) Save(path string) error { return WriteWAVFile(path, w.f, w.buf.Bytes()) }
