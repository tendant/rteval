package timeline

import (
	"bytes"
	"reflect"
	"sync"
	"testing"
	"time"
)

func TestRecorderClockAndOptions(t *testing.T) {
	t0 := time.Now()
	r := NewRecorder(t0)
	at := t0.Add(150 * time.Millisecond)
	rec := r.EventAt(at, AgentAudioStopped, WithSession("s1"), WithAttr("k", 1), WithAdapter("raw", "x"))
	if rec.TNs != int64(150*time.Millisecond) {
		t.Errorf("t_ns = %d", rec.TNs)
	}
	if rec.SessionID != "s1" || rec.Attributes["k"] != 1 || rec.Adapter["raw"] != "x" {
		t.Errorf("options not applied: %+v", rec)
	}
	s := r.Sample("cpu", 0.5, WithUnit("ratio"))
	if s.Kind != KindSample || *s.Value != 0.5 || s.Unit != "ratio" {
		t.Errorf("sample: %+v", s)
	}
	sp := r.Span("tts", t0.Add(time.Second), t0.Add(2*time.Second))
	if sp.Duration() != time.Second {
		t.Errorf("span duration = %v", sp.Duration())
	}
	if r.Len() != 3 {
		t.Errorf("len = %d", r.Len())
	}
}

func TestCursorAndChanged(t *testing.T) {
	r := NewRecorder(time.Now())
	r.Event("a")
	cursor := r.Len()
	ch := r.Changed()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-ch
	}()
	r.Event("b")
	wg.Wait()

	got := r.Since(cursor)
	if len(got) != 1 || got[0].Name != "b" {
		t.Errorf("since cursor: %+v", got)
	}
	if r.Since(99) != nil {
		t.Error("since beyond end should be nil")
	}
}

func TestSinkAndJSONLRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	t0 := time.Date(2026, 9, 19, 12, 0, 0, 0, time.UTC)
	r := NewRecorder(t0)
	r.AddSink(w.Sink())
	r.EventAt(t0.Add(time.Millisecond), UserAudioStarted, WithSession("s"), WithInteraction("i1"))
	r.Sample("scheduler_lag_ms", 1.5, WithUnit("ms"))
	r.Span("tts", t0, t0.Add(time.Second), WithSpan("sp1", ""))
	if err := w.Err(); err != nil {
		t.Fatal(err)
	}

	got, err := ReadAll(&buf)
	if err != nil {
		t.Fatal(err)
	}
	want := r.Records()
	// Wall round-trips through RFC3339Nano; compare on UTC.
	for i := range want {
		want[i].Wall = want[i].Wall.UTC()
		got[i].Wall = got[i].Wall.UTC()
	}
	// JSON numbers decode as float64 in map[string]any; not used here.
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip mismatch\n got %+v\nwant %+v", got, want)
	}
}

func TestQuery(t *testing.T) {
	r := NewRecorder(time.Now())
	t0 := r.T0()
	r.EventAt(t0.Add(10*time.Millisecond), UserAudioStarted)
	r.EventAt(t0.Add(20*time.Millisecond), AgentAudioStarted)
	r.EventAt(t0.Add(30*time.Millisecond), UserAudioStarted)
	r.EventAt(t0.Add(40*time.Millisecond), AgentAudioStopped)
	recs := r.Records()

	ev := Events(recs, UserAudioStarted)
	if len(ev) != 2 {
		t.Fatalf("events: %d", len(ev))
	}
	if s := Select(ev, Occurrence{Mode: "latest"}); len(s) != 1 || s[0].TNs != int64(30*time.Millisecond) {
		t.Errorf("latest: %+v", s)
	}
	if s := Select(ev, Occurrence{Mode: "nth", N: 3}); s != nil {
		t.Errorf("nth beyond end should be nil")
	}
	if s := Select(ev, Occurrence{}); len(s) != 1 || s[0].TNs != int64(10*time.Millisecond) {
		t.Errorf("first: %+v", s)
	}
	if s := Select(ev, Occurrence{Mode: "all"}); len(s) != 2 {
		t.Errorf("all: %+v", s)
	}
	to, ok := FirstAfter(recs, AgentAudioStopped, int64(30*time.Millisecond))
	if !ok || to.TNs != int64(40*time.Millisecond) {
		t.Errorf("first after: %+v %v", to, ok)
	}
	if _, ok := FirstAfter(recs, AgentAudioStopped, int64(40*time.Millisecond)); ok {
		t.Error("strictly-after should not match equal t_ns")
	}
}

// TestChangedNoLostWakeup pins the documented usage: fetch Changed before
// scanning, and an append racing the scan still wakes the waiter.
func TestChangedNoLostWakeup(t *testing.T) {
	r := NewRecorder(time.Now())
	for i := 0; i < 200; i++ {
		cursor := r.Len()
		go r.Event("x")
		ch := r.Changed()
		if len(r.Since(cursor)) == 0 {
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				t.Fatal("lost wakeup")
			}
		}
	}
}
