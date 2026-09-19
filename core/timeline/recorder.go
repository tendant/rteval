package timeline

import (
	"sync"
	"time"
)

// Sink receives every record as it is appended. Sinks must be fast and must
// not block; the JSONL Writer is the usual sink.
type Sink func(Record)

// Recorder is a thread-safe, append-only timeline with a t0-relative clock.
//
// Consumers that need to wait for new records use the Len/Since/Changed
// triple: take a cursor with Len, read new records with Since(cursor), and
// block on Changed() until more arrive.
type Recorder struct {
	t0 time.Time

	mu      sync.Mutex
	records []Record
	sinks   []Sink
	changed chan struct{} // closed and replaced on every append
}

// NewRecorder creates a recorder whose t_ns origin is t0. t0 must come from
// time.Now() (or a clock that carries a monotonic reading).
func NewRecorder(t0 time.Time) *Recorder {
	return &Recorder{t0: t0, changed: make(chan struct{})}
}

// T0 returns the run origin.
func (r *Recorder) T0() time.Time { return r.t0 }

// Now returns the current offset from t0.
func (r *Recorder) Now() time.Duration { return time.Since(r.t0) }

// AddSink registers a sink for all future records.
func (r *Recorder) AddSink(s Sink) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sinks = append(r.sinks, s)
}

// Event appends an event stamped now.
func (r *Recorder) Event(name string, opts ...Option) Record {
	return r.EventAt(time.Now(), name, opts...)
}

// EventAt appends an event stamped at t. Used when the observation time is
// known but differs from the detection time, e.g. agent.audio.stopped is
// stamped with the last received audio frame (design §14.2).
func (r *Recorder) EventAt(t time.Time, name string, opts ...Option) Record {
	rec := Record{Kind: KindEvent, Name: name, TNs: t.Sub(r.t0).Nanoseconds(), Wall: t}
	return r.append(rec, opts)
}

// Sample appends a measurement stamped now.
func (r *Recorder) Sample(name string, value float64, opts ...Option) Record {
	t := time.Now()
	v := value
	rec := Record{Kind: KindSample, Name: name, TNs: t.Sub(r.t0).Nanoseconds(), Wall: t, Value: &v}
	return r.append(rec, opts)
}

// Span appends a completed span.
func (r *Recorder) Span(name string, start, end time.Time, opts ...Option) Record {
	rec := Record{
		Kind: KindSpan, Name: name,
		TNs: start.Sub(r.t0).Nanoseconds(), EndTNs: end.Sub(r.t0).Nanoseconds(),
		Wall: start,
	}
	return r.append(rec, opts)
}

// Append adds a fully-formed record (used by replay to reload a timeline).
func (r *Recorder) Append(rec Record) Record { return r.append(rec, nil) }

func (r *Recorder) append(rec Record, opts []Option) Record {
	for _, o := range opts {
		o(&rec)
	}
	r.mu.Lock()
	r.records = append(r.records, rec)
	sinks := r.sinks
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
	for _, s := range sinks {
		s(rec)
	}
	return rec
}

// Len returns the number of records; use it as a cursor.
func (r *Recorder) Len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.records)
}

// Since returns a copy of the records appended at or after cursor.
func (r *Recorder) Since(cursor int) []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cursor >= len(r.records) {
		return nil
	}
	out := make([]Record, len(r.records)-cursor)
	copy(out, r.records[cursor:])
	return out
}

// Records returns a copy of all records.
func (r *Recorder) Records() []Record { return r.Since(0) }

// Changed returns a channel that is closed when the next record is appended.
// Callers must re-fetch it after each wake-up, and must fetch it BEFORE
// scanning with Since: fetching after the scan can miss an append that
// happened in between and then wait forever.
//
//	for {
//		ch := rec.Changed()
//		if found(rec.Since(cursor)) { return }
//		<-ch
//	}
func (r *Recorder) Changed() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}
