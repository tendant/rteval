// Package metrics defines vendor-neutral metric summaries (design §32).
// A metric is a named series of float64 observations; a Summary is its
// nearest-rank percentile digest.
package metrics

import "sort"

// Summary is the digest of one metric.
type Summary struct {
	Count int     `json:"count"`
	Min   float64 `json:"min"`
	P50   float64 `json:"p50"`
	P95   float64 `json:"p95"`
	P99   float64 `json:"p99"`
	Max   float64 `json:"max"`
	Mean  float64 `json:"mean"`
	Sum   float64 `json:"sum"`
}

// Set maps metric names to summaries.
type Set map[string]Summary

// Summarize digests a series with nearest-rank percentiles.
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
	var sum float64
	for _, v := range s {
		sum += v
	}
	return Summary{Count: len(s), Min: s[0], P50: pct(50), P95: pct(95), P99: pct(99), Max: s[len(s)-1], Mean: sum / float64(len(s)), Sum: sum}
}

// Collector accumulates observations by metric name.
type Collector struct {
	values map[string][]float64
}

// Add records one observation.
func (c *Collector) Add(name string, v float64) {
	if c.values == nil {
		c.values = map[string][]float64{}
	}
	c.values[name] = append(c.values[name], v)
}

// AddAll records many observations.
func (c *Collector) AddAll(name string, vs []float64) {
	for _, v := range vs {
		c.Add(name, v)
	}
}

// Set digests everything collected.
func (c *Collector) Set() Set {
	out := Set{}
	for name, vs := range c.values {
		out[name] = Summarize(vs)
	}
	return out
}

// Names returns collected metric names in lexical order.
func (c *Collector) Names() []string {
	out := make([]string, 0, len(c.values))
	for n := range c.values {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Names returns the set's metric names in lexical order.
func (s Set) Names() []string {
	out := make([]string, 0, len(s))
	for n := range s {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Values returns a copy of the raw observations by metric name.
func (c *Collector) Values() map[string][]float64 {
	out := make(map[string][]float64, len(c.values))
	for n, vs := range c.values {
		out[n] = append([]float64(nil), vs...)
	}
	return out
}
