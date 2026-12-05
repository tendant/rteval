package functional

import (
	"github.com/tendant/rteval/core/metrics"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/timeline"
)

// Sample names the runner and adapters record that belong in every run's
// metrics. Cumulative samples (usage) contribute their last value; series
// contribute every value.
var (
	cumulativeSamples = []string{"usage_audio_seconds"}
	seriesSamples     = []string{"scheduler_lag_ms", SamplePlaybackQueue}
)

// Metrics digests a run: oracle measurements (design §32), billed usage
// (§38) and generator health (§25).
func Metrics(oracles []result.OracleResult, recs []timeline.Record) metrics.Set {
	var c metrics.Collector
	for name, vs := range (result.ScenarioResult{Oracles: oracles}).MetricValues() {
		c.AddAll(name, vs)
	}
	for _, name := range cumulativeSamples {
		if ss := timeline.Samples(recs, name); len(ss) > 0 {
			c.Add(name, *ss[len(ss)-1].Value)
		}
	}
	for _, name := range seriesSamples {
		for _, s := range timeline.Samples(recs, name) {
			c.Add(name, *s.Value)
		}
	}
	return c.Set()
}
