package external

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/adapter/canonical/wire"
	"github.com/tendant/rteval/fault"
)

// stdioLink is the reference protocol as JSON lines over a bridge's stdin
// and stdout, with the session's faults applied as the WebSocket transport
// applies them: network latency/jitter in both directions (order
// preserved), a slow reader, and an abrupt disconnect (the bridge is
// killed).
type stdioLink struct {
	cmd    *exec.Cmd
	stdin  *os.File
	stdout *os.File
	log    *os.File
	tail   *tailBuffer

	wmu sync.Mutex
	in  chan inbound

	exited  chan struct{}
	waitErr error
	killed  atomic.Bool
	closing atomic.Bool

	sendDelay, recvDelay *fault.Delayer
	slowReader           time.Duration
	outbound             chan outbound
	writerDone           chan struct{}

	closeOnce sync.Once
}

type inbound struct {
	m   wire.Message
	err error
	at  time.Time
}

type outbound struct {
	line []byte
	at   time.Time
}

func launch(cmd *exec.Cmd, log *os.File, spec *fault.Spec) (*stdioLink, error) {
	childIn, stdin, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		childIn.Close()
		stdin.Close()
		return nil, err
	}
	l := &stdioLink{cmd: cmd, stdin: stdin, stdout: stdout, log: log, tail: &tailBuffer{max: 4096},
		in: make(chan inbound, 4096), exited: make(chan struct{})}
	cmd.Stdin, cmd.Stdout = childIn, childOut
	if log != nil {
		cmd.Stderr = io.MultiWriter(l.tail, log)
	} else {
		cmd.Stderr = l.tail
	}
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{childIn, stdin, stdout, childOut} {
			f.Close()
		}
		return nil, err
	}
	childIn.Close()
	childOut.Close()
	go func() {
		l.waitErr = cmd.Wait()
		close(l.exited)
	}()
	if spec != nil {
		if n := spec.Network; n != nil && (n.Latency > 0 || n.Jitter > 0) {
			l.sendDelay = fault.NewDelayer(*n)
			l.recvDelay = fault.NewDelayer(fault.Network{Latency: n.Latency, Jitter: n.Jitter, Seed: n.Seed + 1})
			l.outbound = make(chan outbound, 4096)
			l.writerDone = make(chan struct{})
			go l.writer()
		}
		if c := spec.Client; c != nil {
			l.slowReader = c.SlowReader
			if c.DisconnectAfter > 0 {
				time.AfterFunc(c.DisconnectAfter, func() { l.kill() })
			}
		}
	}
	go l.reader()
	return l, nil
}

func (l *stdioLink) reader() {
	r := bufio.NewReaderSize(l.stdout, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var in inbound
			if m, derr := wire.Decode(bytes.TrimSpace(line)); derr != nil {
				in.err = &canonical.BadMessageError{Err: derr}
			} else {
				in.m = m
			}
			in.at = time.Now()
			if l.recvDelay != nil {
				in.at = l.recvDelay.Next()
			}
			l.in <- in
		}
		if err != nil {
			// stdout closed: the bridge exited (or is about to).
			select {
			case <-l.exited:
			case <-time.After(2 * time.Second):
			}
			l.in <- inbound{err: l.exitError()}
			return
		}
	}
}

func (l *stdioLink) exitError() error {
	if l.closing.Load() {
		return io.EOF
	}
	status := "still running"
	select {
	case <-l.exited:
		status = fmt.Sprint(l.waitErr)
		if l.waitErr == nil {
			status = "exit status 0"
		}
	default:
	}
	if l.killed.Load() {
		status = "killed (client disconnect fault)"
	}
	return fmt.Errorf("bridge closed its stdout (%s)%s", status, l.stderrTail())
}

func (l *stdioLink) writer() {
	defer close(l.writerDone)
	for o := range l.outbound {
		if err := fault.Wait(context.Background(), o.at); err != nil {
			return
		}
		l.write(o.line)
	}
}

func (l *stdioLink) write(line []byte) error {
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_, err := l.stdin.Write(line)
	return err
}

func (l *stdioLink) send(m wire.Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if l.outbound != nil {
		if l.closing.Load() {
			return io.ErrClosedPipe
		}
		l.outbound <- outbound{line: b, at: l.sendDelay.Next()}
		return nil
	}
	if err := l.write(b); err != nil {
		return fmt.Errorf("write to bridge: %w%s", err, l.stderrTail())
	}
	return nil
}

// SendMessage implements canonical.Link.
func (l *stdioLink) SendMessage(_ context.Context, m wire.Message) error { return l.send(m) }

// SendAudio implements canonical.Link: base64 PCM in an audio message.
func (l *stdioLink) SendAudio(_ context.Context, pcm []byte) error {
	return l.send(wire.Message{Type: wire.Audio, Data: pcm})
}

// Receive implements canonical.Link.
func (l *stdioLink) Receive(ctx context.Context) (wire.Message, error) {
	if l.slowReader > 0 {
		if err := fault.Wait(ctx, time.Now().Add(l.slowReader)); err != nil {
			return wire.Message{}, err
		}
	}
	select {
	case in := <-l.in:
		if in.err != nil {
			return wire.Message{}, in.err
		}
		if err := fault.Wait(ctx, in.at); err != nil {
			return wire.Message{}, err
		}
		return in.m, nil
	case <-ctx.Done():
		return wire.Message{}, ctx.Err()
	}
}

// IsClosed implements canonical.Link: only an end of stream after rteval
// closed the session is normal.
func (l *stdioLink) IsClosed(err error) bool { return errors.Is(err, io.EOF) }

// Close implements canonical.Link: flush, close the bridge's stdin, give
// it two seconds to exit, then kill it.
func (l *stdioLink) Close() error {
	l.closeOnce.Do(func() {
		l.closing.Store(true)
		if l.outbound != nil {
			close(l.outbound)
			select {
			case <-l.writerDone:
			case <-time.After(time.Second):
			}
		}
		l.stdin.Close()
		select {
		case <-l.exited:
		case <-time.After(2 * time.Second):
			l.kill()
			<-l.exited
		}
		l.stdout.Close()
		if l.log != nil {
			l.log.Close()
		}
	})
	return nil
}

func (l *stdioLink) kill() {
	l.killed.Store(true)
	if l.cmd.Process != nil {
		l.cmd.Process.Kill()
	}
}

// exitedCleanly reports, after Close, whether the bridge exited by itself
// with status 0.
func (l *stdioLink) exitedCleanly() bool {
	select {
	case <-l.exited:
		return l.waitErr == nil && !l.killed.Load()
	default:
		return false
	}
}

func (l *stdioLink) stderrTail() string {
	t := strings.TrimSpace(l.tail.String())
	if t == "" {
		return ""
	}
	return "\nbridge stderr (last lines):\n" + t
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}
