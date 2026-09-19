package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEcho(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		for {
			f, err := c.Receive(r.Context())
			if err != nil {
				return
			}
			if err := c.Send(r.Context(), f); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	for _, f := range []Frame{{Text, []byte(`{"a":1}`)}, {Binary, []byte{0, 1, 2}}} {
		if err := c.Send(ctx, f); err != nil {
			t.Fatal(err)
		}
		got, err := c.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if got.Type != f.Type || string(got.Data) != string(f.Data) {
			t.Errorf("got %v %q want %v %q", got.Type, got.Data, f.Type, f.Data)
		}
	}
	if err := c.Send(ctx, Frame{Type: 0}); err == nil {
		t.Error("invalid frame type should error")
	}
}

func TestCloseAfterPeerClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r)
		if err != nil {
			return
		}
		c.Close() // server closes first
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Receive(ctx); err == nil {
		t.Fatal("expected close from peer")
	}
	if err := c.Close(); err != nil {
		t.Errorf("closing an already-closed connection should succeed: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("second close: %v", err)
	}
}

func TestDialError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := Dial(ctx, "ws://127.0.0.1:1", nil); err == nil {
		t.Fatal("expected dial error")
	}
}
