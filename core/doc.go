// Package core and its subpackages define the vendor-neutral model of the
// framework: capabilities, scenarios, canonical stream items, sessions,
// timelines, oracles, and results.
//
// Dependency rule (design §6): core must never import an adapter, a
// transport, a runner, an evaluator, or a provider SDK. deps_test.go
// enforces this.
package core
