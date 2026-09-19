package timeline

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// Writer streams records as JSON Lines. It flushes after every record so a
// crash preserves everything observed so far (design §30).
type Writer struct {
	mu  sync.Mutex
	w   *bufio.Writer
	err error
}

// NewWriter wraps w.
func NewWriter(w io.Writer) *Writer { return &Writer{w: bufio.NewWriter(w)} }

// Write appends one record. Errors are sticky and returned by Err.
func (w *Writer) Write(rec Record) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return
	}
	b, err := json.Marshal(rec)
	if err != nil {
		w.err = err
		return
	}
	if _, err = w.w.Write(append(b, '\n')); err != nil {
		w.err = err
		return
	}
	w.err = w.w.Flush()
}

// Err returns the first error encountered.
func (w *Writer) Err() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.err
}

// Sink adapts the writer to a Recorder sink.
func (w *Writer) Sink() Sink { return w.Write }

// ReadAll parses a JSONL stream into records.
func ReadAll(r io.Reader) ([]Record, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var out []Record
	line := 0
	for sc.Scan() {
		line++
		b := sc.Bytes()
		if len(b) == 0 {
			continue
		}
		var rec Record
		if err := json.Unmarshal(b, &rec); err != nil {
			return out, fmt.Errorf("timeline line %d: %w", line, err)
		}
		out = append(out, rec)
	}
	return out, sc.Err()
}
