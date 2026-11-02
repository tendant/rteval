package canonical

import (
	"context"

	"github.com/tendant/rteval/adapter/canonical/wire"
	"github.com/tendant/rteval/transport/websocket"
)

// Link carries protocol messages and audio between the adapter and its
// peer: a WebSocket (JSON text frames, binary audio frames) or an external
// bridge's stdio (JSON lines, base64 audio). Receive returns audio as a
// message of type wire.Audio with Data set.
type Link interface {
	SendMessage(ctx context.Context, m wire.Message) error
	SendAudio(ctx context.Context, pcm []byte) error
	Receive(ctx context.Context) (wire.Message, error)
	// IsClosed reports whether err from Receive is the peer closing
	// normally rather than a failure.
	IsClosed(err error) bool
	Close() error
}

// BadMessageError is a message that could not be decoded. The session
// records it and keeps reading.
type BadMessageError struct{ Err error }

func (e *BadMessageError) Error() string { return "bad message: " + e.Err.Error() }
func (e *BadMessageError) Unwrap() error { return e.Err }

// WebSocketLink is the reference protocol over a WebSocket.
func WebSocketLink(c *websocket.Conn) Link { return wsLink{c} }

type wsLink struct{ c *websocket.Conn }

func (l wsLink) SendMessage(ctx context.Context, m wire.Message) error {
	return l.c.Send(ctx, websocket.Frame{Type: websocket.Text, Data: wire.Encode(m)})
}

func (l wsLink) SendAudio(ctx context.Context, pcm []byte) error {
	return l.c.Send(ctx, websocket.Frame{Type: websocket.Binary, Data: pcm})
}

func (l wsLink) Receive(ctx context.Context) (wire.Message, error) {
	f, err := l.c.Receive(ctx)
	if err != nil {
		return wire.Message{}, err
	}
	if f.Type == websocket.Binary {
		return wire.Message{Type: wire.Audio, Data: f.Data}, nil
	}
	m, err := wire.Decode(f.Data)
	if err != nil {
		return wire.Message{}, &BadMessageError{err}
	}
	return m, nil
}

func (wsLink) IsClosed(err error) bool { return websocket.IsClosed(err) }
func (l wsLink) Close() error          { return l.c.Close() }
