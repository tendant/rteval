package external

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tendant/rteval/core/capability"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/stream"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/core/timeline"
	"github.com/tendant/rteval/fault"
)

// bridge is a scripted bridge; argv[1] picks how it (mis)behaves.
const bridge = `
import json, sys, time
mode = sys.argv[1]
def send(m): sys.stdout.write(json.dumps(m) + "\n"); sys.stdout.flush()
start = json.loads(sys.stdin.readline())
print("bridge got protocol", start.get("protocol"), "config", start.get("config"), file=sys.stderr, flush=True)
if mode == "die":
    print("cannot reach the service", file=sys.stderr, flush=True); sys.exit(3)
if mode == "silent":
    time.sleep(30); sys.exit(0)
started = {"type": "session.started", "session_id": "b1", "protocol": 1, "capabilities": ["text.input", "observe.agent_text"]}
if mode == "noproto": del started["protocol"]
if mode == "oldproto": started["protocol"] = 9
send(started)
for line in sys.stdin:
    m = json.loads(line)
    if m["type"] == "input.text":
        if mode == "crash":
            print("segfault in the vendor SDK", file=sys.stderr, flush=True); sys.exit(1)
        if mode == "vendor":
            send({"type": "event", "name": "response.audio_transcript.delta", "id": "v1"})
        send({"type": "agent.text", "text": "echo " + m["text"], "final": True})
    elif m["type"] == "session.close":
        if mode in ("hang", "vendor"): time.sleep(30)
        break
`

func cfg(t *testing.T, mode string, caps ...capability.Capability) target.Config {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not found")
	}
	if caps == nil {
		caps = []capability.Capability{capability.TextInput}
	}
	return target.Config{Name: "b", Adapter: Name, Command: []string{"python3", "-c", bridge, mode},
		Capabilities: caps, Config: map[string]string{"api_key": "k"}}
}

func open(t *testing.T, ctx context.Context, c target.Config) (session.Session, *stdioLink, error) {
	t.Helper()
	s, l, err := Adapter{}.open(ctx, c, timeline.NewRecorder(time.Now()))
	if err != nil {
		return nil, nil, err
	}
	return s, l, nil
}

func roundTrip(t *testing.T, s session.Session) (string, time.Duration) {
	t.Helper()
	start := time.Now()
	if err := s.Send(context.Background(), &stream.Text{Role: stream.RoleUser, Text: "hi", Final: true}); err != nil {
		t.Fatal(err)
	}
	select {
	case it := <-s.Receive():
		if v, ok := it.(*stream.Text); ok {
			return v.Text, time.Since(start)
		}
		t.Fatalf("got %#v", it)
	case <-time.After(5 * time.Second):
		t.Fatal("no answer")
	}
	return "", 0
}

func TestRoundTripLogAndCleanClose(t *testing.T) {
	dir := t.TempDir()
	s, l, err := open(t, session.WithLogDir(context.Background(), dir), cfg(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := roundTrip(t, s); got != "echo hi" {
		t.Errorf("got %q", got)
	}
	s.Close()
	if !l.exitedCleanly() {
		t.Error("bridge should exit by itself on session.close")
	}
	log, _ := os.ReadFile(filepath.Join(dir, LogFile))
	if !strings.Contains(string(log), "bridge got protocol 1 config {'api_key': 'k'}") {
		t.Errorf("bridge.log: %q", log)
	}
}

func TestHandshakeFailures(t *testing.T) {
	HandshakeTimeout = time.Second
	defer func() { HandshakeTimeout = 15 * time.Second }()
	for mode, want := range map[string]string{
		"noproto":  `must echo "protocol": 1`,
		"oldproto": "peer speaks protocol 9",
		"die":      "cannot reach the service",
		"silent":   "deadline exceeded",
	} {
		_, _, err := open(t, context.Background(), cfg(t, mode))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want %q", mode, err, want)
		}
	}
	_, _, err := open(t, context.Background(), cfg(t, "ok", capability.TextInput, capability.AudioInput))
	if err == nil || !strings.Contains(err.Error(), "[audio.input]") {
		t.Errorf("undeclared capability: got %v", err)
	}
}

func TestCrashIsAFatalTransportError(t *testing.T) {
	s, _, err := open(t, context.Background(), cfg(t, "crash"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Send(context.Background(), &stream.Text{Text: "hi"})
	select {
	case it := <-s.Receive():
		e, ok := it.(*stream.Error)
		if !ok || !e.Fatal || !strings.Contains(e.Message, "exit status 1") || !strings.Contains(e.Message, "segfault in the vendor SDK") {
			t.Errorf("got %#v", it)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no error after the bridge died")
	}
}

func TestHangingBridgeIsKilledOnClose(t *testing.T) {
	s, l, err := open(t, context.Background(), cfg(t, "hang"))
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	s.Close()
	if d := time.Since(start); d > 4*time.Second || l.exitedCleanly() {
		t.Errorf("close took %s, clean=%v", d, l.exitedCleanly())
	}
}

func TestNetworkFaultDelaysBothWays(t *testing.T) {
	spec := &fault.Spec{Network: &fault.Network{Latency: 150 * time.Millisecond}}
	s, _, err := open(t, fault.With(context.Background(), spec), cfg(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, d := roundTrip(t, s); d < 300*time.Millisecond {
		t.Errorf("round trip %s, want >= 300ms with 150ms each way", d)
	}
}

func TestCapabilitiesComeFromTheTarget(t *testing.T) {
	c := target.Config{Capabilities: []capability.Capability{capability.AudioInput}}
	if got := session.CapabilitiesOf(Adapter{}, c); !got.Has(capability.AudioInput) || len(got) != 1 {
		t.Errorf("%v", got)
	}
	if _, err := (Adapter{}).Open(context.Background(), target.Config{Name: "x", Command: []string{"true"}}, nil); err == nil || !strings.Contains(err.Error(), "capabilities are required") {
		t.Errorf("got %v", err)
	}
}

func TestConform(t *testing.T) {
	status := func(cs []Check) map[string]string {
		m := map[string]string{}
		for _, c := range cs {
			m[c.Name] = c.Status
			t.Logf("%-4s %-16s %s", c.Status, c.Name, c.Detail)
		}
		return m
	}
	good := status(Conform(context.Background(), cfg(t, "ok")))
	for _, n := range []string{"handshake", "capabilities", "reply", "canonical events", "close"} {
		if good[n] != "ok" {
			t.Errorf("good bridge: %s = %q", n, good[n])
		}
	}
	bad := status(Conform(context.Background(), cfg(t, "vendor")))
	if bad["canonical events"] != "FAIL" || bad["close"] != "FAIL" || bad["reply"] != "ok" {
		t.Errorf("vendor bridge: %v", bad)
	}
	if st := status(Conform(context.Background(), cfg(t, "noproto"))); st["handshake"] != "FAIL" || len(st) != 1 {
		t.Errorf("noproto: %v", st)
	}
}
