package functional

import (
	"sort"

	"github.com/tendant/rteval/core/result"
)

// Summary holds percentiles of one named metric across a run.
type Summary struct {
	Count int     `json:"count"`
	Min   float64 `json:"min"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
	Max   float64 `json:"max"`
}

// Metrics collects the measurements reported by oracles into named
// summaries (design §32). An oracle reports Measured["metric"] (the name),
// and either Measured["value_ms"] or Measured["values_ms"].
func Metrics(oracles []result.OracleResult) map[string]Summary {
	values := map[string][]float64{}
	for _, o := range oracles {
		name, _ := o.Measured["metric"].(string)
		if name == "" {
			continue
		}
		if v, ok := o.Measured["value_ms"].(float64); ok {
			values[name] = append(values[name], v)
		}
		if vs, ok := o.Measured["values_ms"].([]float64); ok {
			values[name] = append(values[name], vs...)
		}
	}
	out := map[string]Summary{}
	for name, vs := range values {
		out[name] = Summarize(vs)
	}
	return out
}

// Summarize computes nearest-rank percentiles.
func Summarize(vs []float64) Summary {
	if len(vs) == 0 {
		return Summary{}
	}
	s := append([]float64(nil), vs...)
	sort.Float64s(s)
	pct := func(p float64) float64 {
		i := int(p/100*float64(len(s))+0.5) - 1
		if i < 0 {
			i = 0
		}
		if i >= len(s) {
			i = len(s) - 1
		}
		return s[i]
	}
	return Summary{Count: len(s), Min: s[0], P50: pct(50), P95: pct(95), P99: pct(99), Max: s[len(s)-1]}
}
