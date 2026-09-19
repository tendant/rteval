// Package tool implements the action-agent oracles (design §16, §19):
//
//	tool_calls:
//	  name: calendar.create
//	  eq: 1                    # or min / max; default min 1
//	  arguments: {date: "2026-09-25"}   # subset of the last call's arguments
//
//	state:
//	  pointer: /counts/calendar.create  # JSON pointer into state.json (default: root)
//	  equals: 1                         # exact value, or
//	  expect: {calendar: {matching_events: 1}}  # subset match
//	  length: 1                         # array length
//
// tool_calls reads tool.requested events; state reads the final-state
// snapshot the runner stored in the artifact. A correct spoken answer is not
// proof the action happened exactly once; these two are.
package tool

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Oracle kinds.
const (
	KindToolCalls = "tool_calls"
	KindState     = "state"
)

// StateFile is the artifact file the state oracle reads.
const StateFile = "state.json"

// Register adds both oracles to r.
func Register(r *oracle.Registry) {
	r.Register(KindToolCalls, newToolCalls)
	r.Register(KindState, newState)
}

// --- tool_calls ---

type callsParams struct {
	Name      string         `yaml:"name"`
	Eq        *int           `yaml:"eq"`
	Min       *int           `yaml:"min"`
	Max       *int           `yaml:"max"`
	Arguments map[string]any `yaml:"arguments"`
}

type toolCalls struct{ p callsParams }

func newToolCalls(decl scenario.Oracle) (oracle.Oracle, error) {
	var p callsParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if p.Name == "" {
		return nil, fmt.Errorf("name is required")
	}
	if p.Eq == nil && p.Min == nil && p.Max == nil {
		one := 1
		p.Min = &one
	}
	return &toolCalls{p: p}, nil
}

func (o *toolCalls) Name() string {
	var parts []string
	if o.p.Eq != nil {
		parts = append(parts, fmt.Sprintf("== %d", *o.p.Eq))
	}
	if o.p.Min != nil {
		parts = append(parts, fmt.Sprintf(">= %d", *o.p.Min))
	}
	if o.p.Max != nil {
		parts = append(parts, fmt.Sprintf("<= %d", *o.p.Max))
	}
	return fmt.Sprintf("tool_calls(%s %s)", o.p.Name, strings.Join(parts, ", "))
}

func (o *toolCalls) Evaluate(in oracle.Input) result.OracleResult {
	var calls []timeline.Record
	for _, r := range timeline.Events(in.Records, timeline.ToolRequested) {
		if n, _ := r.Attributes["name"].(string); n == o.p.Name {
			calls = append(calls, r)
		}
	}
	n := len(calls)
	res := result.OracleResult{Name: o.Name(), Outcome: result.PASS, Measured: map[string]any{"count": n, "metric": "tool_calls_" + o.p.Name, "value": float64(n)}}
	var why []string
	if o.p.Eq != nil && n != *o.p.Eq {
		why = append(why, fmt.Sprintf("want == %d", *o.p.Eq))
	}
	if o.p.Min != nil && n < *o.p.Min {
		why = append(why, fmt.Sprintf("want >= %d", *o.p.Min))
	}
	if o.p.Max != nil && n > *o.p.Max {
		why = append(why, fmt.Sprintf("want <= %d", *o.p.Max))
	}
	if len(o.p.Arguments) > 0 && n > 0 {
		got, _ := calls[n-1].Attributes["arguments"].(map[string]any)
		if missing := subsetMismatch(o.p.Arguments, got, ""); missing != "" {
			why = append(why, "arguments: "+missing)
		}
		res.Measured["arguments"] = got
	}
	if len(why) > 0 {
		res.Outcome = result.FAIL
		res.Reason = fmt.Sprintf("%s called %d time(s); %s", o.p.Name, n, strings.Join(why, "; "))
	}
	return res
}

// --- state ---

type stateParams struct {
	Pointer string `yaml:"pointer"`
	Equals  any    `yaml:"equals"`
	Expect  any    `yaml:"expect"`
	Length  *int   `yaml:"length"`
}

type state struct{ p stateParams }

func newState(decl scenario.Oracle) (oracle.Oracle, error) {
	var p stateParams
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if p.Equals == nil && p.Expect == nil && p.Length == nil {
		return nil, fmt.Errorf("one of equals, expect, length is required")
	}
	if p.Pointer != "" && !strings.HasPrefix(p.Pointer, "/") {
		return nil, fmt.Errorf("pointer must be a JSON pointer starting with /")
	}
	return &state{p: p}, nil
}

func (o *state) Name() string {
	ptr := o.p.Pointer
	if ptr == "" {
		ptr = "/"
	}
	return "state(" + ptr + ")"
}

func (o *state) Evaluate(in oracle.Input) result.OracleResult {
	res := result.OracleResult{Name: o.Name(), Measured: map[string]any{}}
	if in.RunDir == "" {
		res.Outcome = result.ERROR
		res.Reason = "no run directory available"
		return res
	}
	b, err := os.ReadFile(filepath.Join(in.RunDir, StateFile))
	if err != nil {
		res.Outcome = result.FAIL
		res.Reason = "no final state captured (target has no state_url, or the fetch failed)"
		return res
	}
	var doc any
	if err := json.Unmarshal(b, &doc); err != nil {
		res.Outcome = result.FAIL
		res.Reason = "state.json is not JSON: " + err.Error()
		return res
	}
	node, ok := resolvePointer(doc, o.p.Pointer)
	if !ok {
		res.Outcome = result.FAIL
		res.Reason = fmt.Sprintf("pointer %s not found in state", o.p.Pointer)
		return res
	}
	res.Measured["value"] = node
	var why []string
	if o.p.Equals != nil && !jsonEqual(norm(o.p.Equals), node) {
		why = append(why, fmt.Sprintf("got %v, want %v", compact(node), compact(o.p.Equals)))
	}
	if o.p.Expect != nil {
		if m := subsetMismatch(norm(o.p.Expect), node, ""); m != "" {
			why = append(why, m)
		}
	}
	if o.p.Length != nil {
		arr, isArr := node.([]any)
		if !isArr {
			why = append(why, "value is not an array")
		} else if len(arr) != *o.p.Length {
			why = append(why, fmt.Sprintf("length %d, want %d", len(arr), *o.p.Length))
		}
	}
	if len(why) > 0 {
		res.Outcome = result.FAIL
		res.Reason = strings.Join(why, "; ")
		return res
	}
	res.Outcome = result.PASS
	return res
}

// resolvePointer follows an RFC 6901 JSON pointer.
func resolvePointer(doc any, ptr string) (any, bool) {
	if ptr == "" {
		return doc, true
	}
	cur := doc
	for _, tok := range strings.Split(strings.TrimPrefix(ptr, "/"), "/") {
		tok = strings.NewReplacer("~1", "/", "~0", "~").Replace(tok)
		switch n := cur.(type) {
		case map[string]any:
			v, ok := n[tok]
			if !ok {
				return nil, false
			}
			cur = v
		case []any:
			var i int
			if _, err := fmt.Sscanf(tok, "%d", &i); err != nil || i < 0 || i >= len(n) {
				return nil, false
			}
			cur = n[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// norm round-trips a YAML-decoded value through JSON so numbers and maps
// compare like the JSON-decoded state.
func norm(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	json.Unmarshal(b, &out)
	return out
}

func jsonEqual(a, b any) bool { return reflect.DeepEqual(norm(a), norm(b)) }

// subsetMismatch reports the first way `want` is not a subset of `got`:
// every key in want must exist in got with an equal (recursively subset)
// value. Returns "" when want is contained in got.
func subsetMismatch(want, got any, path string) string {
	switch w := norm(want).(type) {
	case map[string]any:
		g, ok := norm(got).(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: expected an object, got %v", or(path, "/"), compact(got))
		}
		for k, wv := range w {
			gv, ok := g[k]
			if !ok {
				return fmt.Sprintf("%s/%s: missing", path, k)
			}
			if m := subsetMismatch(wv, gv, path+"/"+k); m != "" {
				return m
			}
		}
		return ""
	default:
		if !jsonEqual(w, got) {
			return fmt.Sprintf("%s: got %v, want %v", or(path, "/"), compact(got), compact(w))
		}
		return ""
	}
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func compact(v any) string {
	b, err := json.Marshal(norm(v))
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
