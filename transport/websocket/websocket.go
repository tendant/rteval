// Package websocket is the WebSocket transport (design §10). It moves typed
// frames and knows nothing about what they mean.
package websocket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"

	ws "github.com/coder/websocket"

	"github.com/tendant/rteval/fault"
)

// FrameType distinguishes text (usually JSON control) from binary (usually
// audio) frames. Realtime protocols rely on this distinction.
type FrameType int

const (
	Text FrameType = iota + 1
	Binary
)

func (t FrameType) String() string {
	switch t {
	case Text:
		return "text"
	case Binary:
		return "binary"
	}
	return fmt.Sprintf("FrameType(%d)", int(t))
}

// Frame is one WebSocket message.
type Frame struct {
	Type FrameType
	Data []byte
}

// Conn is a connected WebSocket. Send and Close may be called concurrently;
// Receive must be called from a single goroutine.
type Conn struct {
	c       *ws.Conn
	writeMu sync.Mutex
	faults  *faults // nil unless the dial context carried a fault.Spec
}

// DialOptions configures Dial.
type DialOptions struct {
	Header http.Header
	// ReadLimit caps the size of a received message; 0 uses 32 MiB, which
	// comfortably fits any single audio chunk.
	ReadLimit int64
	// Subprotocols are offered in Sec-WebSocket-Protocol.
	Subprotocols []string
}

// Dial connects to url. A fault.Spec carried by ctx (see package fault) is
// applied to the connection: injected latency, disconnects and slow reads
// happen here, below the adapter.
func Dial(ctx context.Context, url string, opts *DialOptions) (*Conn, error) {
	if opts == nil {
		opts = &DialOptions{}
	}
	c, _, err := ws.Dial(ctx, url, &ws.DialOptions{HTTPHeader: opts.Header, Subprotocols: opts.Subprotocols})
	if err != nil {
		return nil, fmt.Errorf("websocket dial %s: %w", url, err)
	}
	conn := wrap(c, opts.ReadLimit)
	if spec := fault.FromContext(ctx); spec != nil {
		conn.applyFaults(spec)
	}
	return conn, nil
}

// Accept upgrades an incoming HTTP request. Used by in-repo servers such as
// the mock target so they share this package's framing.
func Accept(w http.ResponseWriter, r *http.Request) (*Conn, error) {
	return AcceptProtocols(w, r)
}

// AcceptProtocols is Accept that selects one of subprotocols if the client
// offers it.
func AcceptProtocols(w http.ResponseWriter, r *http.Request, subprotocols ...string) (*Conn, error) {
	c, err := ws.Accept(w, r, &ws.AcceptOptions{InsecureSkipVerify: true, Subprotocols: subprotocols})
	if err != nil {
		return nil, err
	}
	return wrap(c, 0), nil
}

func wrap(c *ws.Conn, limit int64) *Conn {
	if limit <= 0 {
		limit = 32 << 20
	}
	c.SetReadLimit(limit)
	return &Conn{c: c}
}

// Subprotocol returns the negotiated subprotocol, or "".
func (c *Conn) Subprotocol() string { return c.c.Subprotocol() }

// Send writes one frame.
func (c *Conn) Send(ctx context.Context, f Frame) error {
	if c.faults != nil {
		return c.faults.send(c, ctx, f)
	}
	return c.rawSend(ctx, f)
}

func (c *Conn) rawSend(ctx context.Context, f Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	switch f.Type {
	case Text:
		return c.c.Write(ctx, ws.MessageText, f.Data)
	case Binary:
		return c.c.Write(ctx, ws.MessageBinary, f.Data)
	}
	return fmt.Errorf("websocket: invalid frame type %v", f.Type)
}

// Receive reads the next frame. A closed connection returns an error
// wrapping net.ErrClosed or a *websocket.CloseError; use IsClosed.
func (c *Conn) Receive(ctx context.Context) (Frame, error) {
	if c.faults != nil {
		return c.faults.receive(c, ctx)
	}
	return c.rawReceive(ctx)
}

func (c *Conn) rawReceive(ctx context.Context) (Frame, error) {
	mt, data, err := c.c.Read(ctx)
	if err != nil {
		return Frame{}, err
	}
	switch mt {
	case ws.MessageText:
		return Frame{Type: Text, Data: data}, nil
	default:
		return Frame{Type: Binary, Data: data}, nil
	}
}

// Close performs a normal closure. A connection the peer has already
// closed counts as closed, not as an error: which side wins that race is
// not an observation about the target.
func (c *Conn) Close() error {
	if c.faults != nil {
		c.faults.close()
	}
	err := c.c.Close(ws.StatusNormalClosure, "")
	if err == nil || IsClosed(err) || errors.Is(err, net.ErrClosed) ||
		strings.Contains(err.Error(), "use of closed network connection") {
		return nil
	}
	return err
}

// CloseWithError closes with an application error status.
func (c *Conn) CloseWithError(reason string) error {
	return c.c.Close(ws.StatusInternalError, reason)
}

// IsClosed reports whether err indicates the peer closed the connection.
func IsClosed(err error) bool {
	if err == nil {
		return false
	}
	return ws.CloseStatus(err) != -1
}
