package websocket

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/fault"
)

func echoServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := Accept(w, r)
		if err != nil {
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
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

func TestLatencyDoesNotBlockSenderAndPreservesOrder(t *testing.T) {
	url := echoServer(t)
	ctx := fault.With(context.Background(), &fault.Spec{Network: &fault.Network{Latency: 100 * time.Millisecond, Jitter: 10 * time.Millisecond}})
	c, err := Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	start := time.Now()
	for i := 0; i < 10; i++ {
		if err := c.Send(ctx, Frame{Text, []byte(strconv.Itoa(i))}); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 20*time.Millisecond {
		t.Errorf("sends blocked for %v; injected latency must not stall the sender", d)
	}
	for i := 0; i < 10; i++ {
		f, err := c.Receive(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if string(f.Data) != strconv.Itoa(i) {
			t.Fatalf("order: got %s want %d", f.Data, i)
		}
		if i == 0 {
			if rtt := time.Since(start); rtt < 200*time.Millisecond || rtt > 300*time.Millisecond {
				t.Errorf("first round trip %v, expected ~200-220ms", rtt)
			}
		}
	}
}

func TestDisconnectAfterIsATransportError(t *testing.T) {
	url := echoServer(t)
	ctx := fault.With(context.Background(), &fault.Spec{Client: &fault.Client{DisconnectAfter: 100 * time.Millisecond}})
	c, err := Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	_, err = c.Receive(rctx)
	if err == nil {
		t.Fatal("expected error after disconnect")
	}
	if IsClosed(err) {
		t.Errorf("a client vanishing must not look like a clean close: %v", err)
	}
}

func TestSlowReader(t *testing.T) {
	url := echoServer(t)
	ctx := fault.With(context.Background(), &fault.Spec{Client: &fault.Client{SlowReader: 50 * time.Millisecond}})
	c, err := Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 3; i++ {
		c.Send(ctx, Frame{Text, []byte("x")})
	}
	start := time.Now()
	for i := 0; i < 3; i++ {
		if _, err := c.Receive(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 150*time.Millisecond {
		t.Errorf("3 slow reads took %v, expected >= 150ms", d)
	}
}
