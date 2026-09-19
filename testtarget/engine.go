package testtarget

import (
	"context"
	"sync"
	"time"

	"github.com/tendant/rteval/media"
)

// Emitter is the wire-protocol side of a mock session. The Engine calls it
// from several goroutines; implementations serialise their own writes.
type Emitter interface {
	// Event reports a lifecycle observation using canonical names
	// (vad.speech.started, vad.eot, agent.response.started, ...). A wire
	// protocol that has no equivalent simply drops it.
	Event(name string, attrs map[string]any)
	// Audio delivers one frame of agent audio.
	Audio(pcm []byte)
	// AudioEnd marks the end of a response's audio.
	AudioEnd()
	// Transcript reports what the mock "heard" (for text input).
	Transcript(text string)
}

// Engine is the protocol-independent behaviour of the mock live agent:
// energy VAD on incoming audio, a delayed paced audio response after EOT,
// and cancel-on-speech (barge-in). Both wire front-ends share it.
type Engine struct {
	cfg    Config
	format media.Format
	em     Emitter

	mu          sync.Mutex
	speaking    bool        // user speech in progress
	eotTimer    *time.Timer // fires VADSilence after the last speech frame
	responding  bool
	cancelResp  context.CancelFunc
	stopTimer   *time.Timer // fires StopLatency after speech during response
	respDone    chan struct{}
	utteranceID int
	closed      bool
}

// NewEngine creates an engine that emits through em.
func NewEngine(cfg Config, format media.Format, em Emitter) *Engine {
	return &Engine{cfg: cfg, format: format, em: em}
}

// Audio feeds one frame of user audio.
func (e *Engine) Audio(pcm []byte) {
	isSpeech := media.RMS(pcm) >= e.cfg.VADThreshold
	e.mu.Lock()
	if e.closed || !isSpeech {
		e.mu.Unlock()
		return
	}
	if !e.speaking {
		e.speaking = true
		e.utteranceID++
		e.mu.Unlock()
		e.event("vad.speech.started", nil)
		e.mu.Lock()
	}
	if e.eotTimer != nil {
		e.eotTimer.Stop()
	}
	e.eotTimer = time.AfterFunc(e.cfg.VADSilence, e.endSpeech)
	if e.responding && e.stopTimer == nil {
		e.stopTimer = time.AfterFunc(e.cfg.StopLatency, func() { e.CancelResponse("barge_in") })
	}
	e.mu.Unlock()
}

// Text feeds a text utterance: an instant EOT.
func (e *Engine) Text(text string) {
	e.mu.Lock()
	e.utteranceID++
	e.mu.Unlock()
	e.em.Transcript(text)
	e.event("asr.final", map[string]any{"text": text})
	e.onEOT()
}

// Commit ends the current utterance immediately, as a push-to-talk client
// would.
func (e *Engine) Commit() {
	e.mu.Lock()
	speaking := e.speaking
	e.mu.Unlock()
	if speaking {
		e.endSpeech()
	}
}

// Close stops all timers and any response in flight.
func (e *Engine) Close() {
	e.mu.Lock()
	e.closed = true
	if e.eotTimer != nil {
		e.eotTimer.Stop()
	}
	if e.stopTimer != nil {
		e.stopTimer.Stop()
	}
	cancel := e.cancelResp
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (e *Engine) endSpeech() {
	e.mu.Lock()
	if !e.speaking || e.closed {
		e.mu.Unlock()
		return
	}
	e.speaking = false
	e.mu.Unlock()
	e.event("vad.speech.ended", nil)
	e.onEOT()
}

func (e *Engine) onEOT() {
	e.event("vad.eot", nil)
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	if e.responding {
		// A response is still playing (speech ended before the stop timer
		// fired): cancel it, then answer the new input.
		e.mu.Unlock()
		e.CancelResponse("new_input")
		e.mu.Lock()
	}
	rctx, cancel := context.WithCancel(context.Background())
	e.responding = true
	e.cancelResp = cancel
	e.respDone = make(chan struct{})
	done := e.respDone
	e.mu.Unlock()
	go e.respond(rctx, done)
}

func (e *Engine) respond(ctx context.Context, done chan struct{}) {
	defer close(done)
	select {
	case <-time.After(e.cfg.ResponseDelay):
	case <-ctx.Done():
		return
	}
	e.event("agent.response.started", nil)
	frame := media.Tone(e.format, e.cfg.ToneHz, 0.3, e.cfg.FrameInterval)
	tick := time.NewTicker(e.cfg.FrameInterval)
	defer tick.Stop()
	deadline := time.Now().Add(e.cfg.ResponseDuration)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			e.em.Audio(frame)
		}
	}
	e.finishResponse("agent.response.completed", nil)
}

// CancelResponse stops a playing response. Safe to call when idle.
func (e *Engine) CancelResponse(reason string) {
	e.mu.Lock()
	if !e.responding {
		e.mu.Unlock()
		return
	}
	cancel, done := e.cancelResp, e.respDone
	e.mu.Unlock()
	cancel()
	<-done
	e.finishResponse("agent.response.cancelled", map[string]any{"reason": reason})
}

func (e *Engine) finishResponse(eventName string, attrs map[string]any) {
	e.mu.Lock()
	if !e.responding {
		e.mu.Unlock()
		return
	}
	e.responding = false
	e.cancelResp = nil
	if e.stopTimer != nil {
		e.stopTimer.Stop()
		e.stopTimer = nil
	}
	e.mu.Unlock()
	e.em.AudioEnd()
	e.event(eventName, attrs)
}

func (e *Engine) event(name string, attrs map[string]any) {
	e.mu.Lock()
	utt := e.utteranceID
	e.mu.Unlock()
	if attrs == nil {
		attrs = map[string]any{}
	}
	attrs["utterance"] = utt
	e.em.Event(name, attrs)
}

// Responding reports whether a response is currently playing.
func (e *Engine) Responding() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.responding
}
