// Package scenarios holds the L1 suite: every golden scenario runs against
// the in-repo mock target and must PASS; known-bad mock configurations must
// FAIL on exactly the oracle that should catch them (design §41).
package scenarios

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tendant/rteval/adapter/canonical"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/session"
	"github.com/tendant/rteval/core/target"
	"github.com/tendant/rteval/evaluator"
	"github.com/tendant/rteval/runner/functional"
	"github.com/tendant/rteval/testtarget"
)

func newRunner(t *testing.T) *functional.Runner {
	t.Helper()
	ad := session.NewRegistry()
	ad.Register(canonical.Adapter{})
	return &functional.Runner{Adapters: ad, Oracles: evaluator.DefaultRegistry(),
		Opts: functional.Options{RunsDir: filepath.Join(t.TempDir(), "runs"), Logf: t.Logf}}
}

func mockURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(testtarget.New(testtarget.DefaultConfig()))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http") + "/"
}

func TestGolden(t *testing.T) {
	files, err := filepath.Glob("golden/*.yaml")
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden scenarios: %v", err)
	}
	url := mockURL(t)
	r := newRunner(t)
	for _, f := range files {
		sc, err := scenario.Load(f)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		t.Run(sc.Name, func(t *testing.T) {
			res, err := r.Run(context.Background(), sc, target.Config{Name: "mock", Adapter: canonical.Name, Endpoint: url})
			if err != nil {
				t.Fatal(err)
			}
			for _, o := range res.Oracles {
				t.Logf("%-6s %s %v %s", o.Outcome, o.Name, o.Measured, o.Reason)
			}
			if res.Outcome != result.PASS {
				t.Fatalf("%s: %s", res.Outcome, res.Reason)
			}
		})
	}
}

func TestGoldenCatchesRegressions(t *testing.T) {
	url := mockURL(t)
	r := newRunner(t)
	cases := []struct {
		scenario, query, oracle string
	}{
		{"barge-in-basic", "?stop_latency=500ms", "latency(user.audio.started -> agent.audio.stopped, latest)"},
		{"basic-conversation", "?response_delay=1500ms", "latency(vad.eot -> agent.audio.started, first)"},
		{"basic-conversation", "?error_after=500ms&response_delay=5s", "no_error"},
	}
	for _, c := range cases {
		sc, err := scenario.Load(filepath.Join("golden", c.scenario+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		t.Run(c.scenario+c.query, func(t *testing.T) {
			res, err := r.Run(context.Background(), sc, target.Config{Name: "bad", Adapter: canonical.Name, Endpoint: url + c.query})
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != result.FAIL {
				t.Fatalf("expected FAIL, got %s: %s", res.Outcome, res.Reason)
			}
			for _, o := range res.Oracles {
				want := o.Name == c.oracle
				if want && o.Outcome != result.FAIL {
					t.Errorf("%s should FAIL, got %s", o.Name, o.Outcome)
				}
				if !want && o.Outcome == result.FAIL && c.oracle != "no_error" {
					t.Errorf("%s should not FAIL: %s", o.Name, o.Reason)
				}
			}
		})
	}
}
