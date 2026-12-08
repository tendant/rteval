package testtarget

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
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
	// ToolCall asks the client to run a tool.
	ToolCall(id, name string, args map[string]any)
	// AgentText reports what the agent says in a response.
	AgentText(text string)
}

// ToolDecl is a tool the client offered, with the arguments the mock will
// call it with.
type ToolDecl struct {
	Name      string
	Arguments map[string]any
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
	uttStart    time.Time   // when the current user speech started
	lastSpeech  time.Time   // last speech frame of the current utterance
	eotTimer    *time.Timer // fires VADSilence after the last speech frame
	responding  bool
	cancelResp  context.CancelFunc
	stopTimer   *time.Timer // fires StopLatency after speech during response
	respDone    chan struct{}
	utteranceID int
	closed      bool

	// audioClock: EOT after VADSilence of received non-speech audio, not
	// wall time; a client that stops sending never ends its turn.
	audioClock bool
	inFormat   media.Format  // input format, timing received silence
	quiet      time.Duration // non-speech audio received since the last speech

	tools      []ToolDecl
	toolSeq    int
	toolResult chan string // ids of results received

	// lastText is the latest text utterance ("" after spoken input); the
	// confirm dialogue reads it.
	lastText string
	dialog   dialog
}

// dialog is the confirm-mode state: the action being confirmed.
type dialog struct {
	args  map[string]any
	asked bool
	done  bool
}

// NewEngine creates an engine that emits through em.
func NewEngine(cfg Config, format media.Format, em Emitter) *Engine {
	return &Engine{cfg: cfg, format: format, em: em, toolResult: make(chan string, 16)}
}

// UseAudioClock makes end of turn need VADSilence of received silence,
// as services whose turn detection runs on the input stream do.
func (e *Engine) UseAudioClock(in media.Format) {
	e.mu.Lock()
	e.audioClock = true
	e.inFormat = in
	e.mu.Unlock()
}

// SetTools records the tools the client offered.
func (e *Engine) SetTools(tools []ToolDecl) {
	e.mu.Lock()
	e.tools = tools
	e.mu.Unlock()
}

// ToolResult delivers the client's answer to a tool call.
func (e *Engine) ToolResult(id string) {
	select {
	case e.toolResult <- id:
	default:
	}
}

// Audio feeds one frame of user audio.
func (e *Engine) Audio(pcm []byte) {
	isSpeech := media.RMS(pcm) >= e.cfg.VADThreshold
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return
	}
	if !isSpeech {
		end := false
		if e.audioClock && e.speaking {
			e.quiet += e.inFormat.Duration(len(pcm))
			end = e.quiet >= e.cfg.VADSilence
		}
		e.mu.Unlock()
		if end {
			e.endSpeech()
		}
		return
	}
	e.quiet = 0
	e.lastSpeech = time.Now()
	if !e.speaking {
		e.speaking = true
		e.uttStart = e.lastSpeech
		e.utteranceID++
		e.lastText = ""
		e.mu.Unlock()
		e.event("vad.speech.started", nil)
		e.mu.Lock()
	}
	if e.eotTimer != nil {
		e.eotTimer.Stop()
	}
	if !e.audioClock {
		e.eotTimer = time.AfterFunc(e.cfg.VADSilence, e.endSpeech)
	}
	if e.responding && e.stopTimer == nil {
		if e.cfg.MinBargeIn > 0 {
			// Yield only once the speech has lasted MinBargeIn.
			e.stopTimer = time.AfterFunc(max(e.cfg.StopLatency, e.cfg.MinBargeIn), e.bargeInIfStillSpeaking)
		} else {
			e.stopTimer = time.AfterFunc(e.cfg.StopLatency, func() { e.CancelResponse("barge_in") })
		}
	}
	e.mu.Unlock()
}

// bargeInIfStillSpeaking cancels the response when speech is still
// arriving MinBargeIn after it started (a frame in the last 100 ms, not
// merely the VAD's hangover); otherwise it re-arms for the next sound.
func (e *Engine) bargeInIfStillSpeaking() {
	e.mu.Lock()
	still := e.speaking && time.Since(e.lastSpeech) < 100*time.Millisecond
	if !still {
		e.stopTimer = nil
	}
	e.mu.Unlock()
	if still {
		e.CancelResponse("barge_in")
	}
}

// Text feeds a text utterance: an instant EOT.
func (e *Engine) Text(text string) {
	e.mu.Lock()
	e.utteranceID++
	e.lastText = text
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
	// With MinBargeIn, a short sound during a response is a backchannel:
	// no end of turn, the response plays on.
	backchannel := e.cfg.MinBargeIn > 0 && e.responding && e.lastSpeech.Sub(e.uttStart) < e.cfg.MinBargeIn
	e.mu.Unlock()
	e.event("vad.speech.ended", nil)
	if backchannel {
		return
	}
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
	text := "(response)"
	if e.cfg.ToolMode == "confirm" {
		t, ok := e.confirm(ctx)
		if !ok {
			return
		}
		text = t
	} else if !e.useTool(ctx) {
		return
	}
	select {
	case <-time.After(e.cfg.ResponseDelay):
	case <-ctx.Done():
		return
	}
	e.event("agent.response.started", nil)
	e.em.AgentText(text)
	frame := media.Tone(e.format, e.cfg.ToneHz, 0.3, e.cfg.FrameInterval)
	pace, total := e.cfg.FrameInterval, e.cfg.ResponseDuration
	if e.cfg.Burst > 1 {
		pace = time.Duration(float64(pace) / e.cfg.Burst)
		total = time.Duration(float64(total) / e.cfg.Burst)
	}
	tick := time.NewTicker(pace)
	defer tick.Stop()
	deadline := time.Now().Add(total)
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

// useTool performs the configured tool behaviour before a response: call
// the first offered tool and wait for its result, retrying on timeout in
// "retry" mode (the duplicate-action bug, design §19). It returns false if
// the response was cancelled meanwhile.
func (e *Engine) useTool(ctx context.Context) bool {
	e.mu.Lock()
	mode, tools := e.cfg.ToolMode, e.tools
	e.mu.Unlock()
	if mode == "" || len(tools) == 0 {
		return true
	}
	attempts := 1
	if mode == "retry" {
		attempts = 2
	}
	return e.callTool(ctx, tools[0].Name, tools[0].Arguments, attempts)
}

// callTool calls a tool and waits for its result, re-issuing the call up
// to attempts times on timeout. It returns false if the response was
// cancelled meanwhile; giving up is reported as a tool_timeout error.
func (e *Engine) callTool(ctx context.Context, name string, args map[string]any, attempts int) bool {
	// Drain stale results from earlier turns.
	for {
		select {
		case <-e.toolResult:
			continue
		default:
		}
		break
	}
	for i := 0; i < attempts; i++ {
		e.mu.Lock()
		e.toolSeq++
		id := "call_" + itoa(e.toolSeq)
		e.mu.Unlock()
		e.em.ToolCall(id, name, args)
		timeout := time.NewTimer(e.cfg.ToolTimeout)
		for {
			select {
			case <-ctx.Done():
				timeout.Stop()
				return false
			case got := <-e.toolResult:
				if got == id {
					timeout.Stop()
					select {
					case <-time.After(e.cfg.AnswerDelay):
					case <-ctx.Done():
						return false
					}
					return true
				}
				continue // a late result for an earlier call
			case <-timeout.C:
			}
			break
		}
	}
	// Gave up: respond anyway, as a real agent might, and say so.
	e.event("error", map[string]any{"code": "tool_timeout", "message": "no tool result within " + e.cfg.ToolTimeout.String()})
	return true
}

var (
	correctionRE = regexp.MustCompile(`(?i)\bchange\s+(\w+)\s+to\s+(\S+)`)
	yesRE        = regexp.MustCompile(`(?i)\byes\b`)
	noRE         = regexp.MustCompile(`(?i)\bno\b`)
)

// confirm runs one turn of the confirm dialogue and returns what the agent
// says. The first turn reads the first offered tool's arguments back as a
// question; later turns apply a correction and ask again, call the tool on
// "yes", or drop it on "no".
func (e *Engine) confirm(ctx context.Context) (string, bool) {
	e.mu.Lock()
	tools, said, d := e.tools, e.lastText, &e.dialog
	if len(tools) == 0 {
		e.mu.Unlock()
		return "(response)", true
	}
	name := tools[0].Name
	if d.args == nil {
		d.args = map[string]any{}
		for k, v := range tools[0].Arguments {
			d.args[k] = v
		}
	}
	question := "Shall I run " + name + " with " + describeArgs(d.args) + "?"
	switch {
	case d.done:
		e.mu.Unlock()
		return "Anything else?", true
	case !d.asked:
		d.asked = true
		e.mu.Unlock()
		return question, true
	case correctionRE.MatchString(said):
		m := correctionRE.FindStringSubmatch(said)
		if !e.cfg.IgnoreCorrections {
			d.args[m[1]] = strings.TrimRight(m[2], ".,!?;")
			question = "Shall I run " + name + " with " + describeArgs(d.args) + "?"
		}
		e.mu.Unlock()
		return "Okay. " + question, true
	case yesRE.MatchString(said):
		d.done = true
		args := map[string]any{}
		for k, v := range d.args {
			args[k] = v
		}
		e.mu.Unlock()
		if !e.callTool(ctx, name, args, 1) {
			return "", false
		}
		return "Done, " + name + " completed.", true
	case noRE.MatchString(said):
		d.done = true
		e.mu.Unlock()
		return "Okay, I won't do that.", true
	}
	e.mu.Unlock()
	return "Sorry, I didn't catch that. " + question, true
}

func describeArgs(args map[string]any) string {
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s %v", k, args[k])
	}
	return strings.Join(parts, ", ")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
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
