// Package evaluator wires the built-in Go oracles into a registry.
package evaluator

import (
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/evaluator/asr"
	"github.com/tendant/rteval/evaluator/assertion"
	"github.com/tendant/rteval/evaluator/audio"
	"github.com/tendant/rteval/evaluator/judge"
	"github.com/tendant/rteval/evaluator/latency"
	"github.com/tendant/rteval/evaluator/text"
	"github.com/tendant/rteval/evaluator/tool"
)

// RegisterDefaults registers every built-in oracle kind.
func RegisterDefaults(r *oracle.Registry) {
	assertion.Register(r)
	latency.Register(r)
	asr.Register(r)
	audio.Register(r)
	text.Register(r)
	tool.Register(r)
	judge.Register(r)
}

// DefaultRegistry returns a registry with every built-in oracle.
func DefaultRegistry() *oracle.Registry {
	r := oracle.NewRegistry()
	RegisterDefaults(r)
	return r
}
