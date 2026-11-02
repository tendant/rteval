package metrics

import (
	"math/rand"
	"sort"
)

// BootstrapIters is the number of resamples behind every interval.
const BootstrapIters = 2000

// Interval is a point estimate with a 95% percentile-bootstrap interval.
type Interval struct {
	Value float64 `json:"value"`
	Lo    float64 `json:"lo"`
	Hi    float64 `json:"hi"`
}

// Excludes reports whether v lies outside the interval.
func (iv Interval) Excludes(v float64) bool { return v < iv.Lo || v > iv.Hi }

// Median is the middle value (the mean of the two middle values for an
// even count). Unlike Summary.P50 (nearest rank) it is symmetric, which is
// what a difference of medians needs.
func Median(vs []float64) float64 {
	if len(vs) == 0 {
		return 0
	}
	s := append([]float64(nil), vs...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// MedianCI is the median of vs with a 95% bootstrap interval. The same
// seed and values give the same interval.
func MedianCI(vs []float64, seed int64) Interval {
	iv := Interval{Value: Median(vs)}
	if len(vs) < 2 {
		iv.Lo, iv.Hi = iv.Value, iv.Value
		return iv
	}
	rng := rand.New(rand.NewSource(seed))
	est := make([]float64, BootstrapIters)
	buf := make([]float64, len(vs))
	for i := range est {
		resample(rng, vs, buf)
		est[i] = Median(buf)
	}
	iv.Lo, iv.Hi = percentiles(est)
	return iv
}

// MedianDiffCI is median(b) - median(a) with a 95% bootstrap interval,
// resampling each side independently. An interval that excludes 0 means
// the two are distinguishable at this sample size.
func MedianDiffCI(a, b []float64, seed int64) Interval {
	iv := Interval{Value: Median(b) - Median(a)}
	if len(a) < 2 || len(b) < 2 {
		iv.Lo, iv.Hi = iv.Value, iv.Value
		return iv
	}
	rng := rand.New(rand.NewSource(seed))
	est := make([]float64, BootstrapIters)
	ba, bb := make([]float64, len(a)), make([]float64, len(b))
	for i := range est {
		resample(rng, a, ba)
		resample(rng, b, bb)
		est[i] = Median(bb) - Median(ba)
	}
	iv.Lo, iv.Hi = percentiles(est)
	return iv
}

func resample(rng *rand.Rand, src, dst []float64) {
	for i := range dst {
		dst[i] = src[rng.Intn(len(src))]
	}
}

func percentiles(est []float64) (lo, hi float64) {
	sort.Float64s(est)
	at := func(p float64) float64 {
		i := int(p * float64(len(est)-1))
		return est[i]
	}
	return at(0.025), at(0.975)
}
