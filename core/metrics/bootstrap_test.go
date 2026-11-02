package metrics

import (
	"math/rand"
	"testing"
)

func noisy(seed int64, n int, center float64) []float64 {
	rng := rand.New(rand.NewSource(seed))
	out := make([]float64, n)
	for i := range out {
		out[i] = center + rng.NormFloat64()*30
	}
	return out
}

func TestMedian(t *testing.T) {
	if Median([]float64{3, 1, 2}) != 2 || Median([]float64{4, 1, 3, 2}) != 2.5 || Median(nil) != 0 {
		t.Error("median")
	}
}

func TestMedianCI(t *testing.T) {
	vs := noisy(1, 20, 1000)
	iv := MedianCI(vs, 7)
	if iv.Excludes(iv.Value) || iv.Hi-iv.Lo > 100 || iv.Excludes(1000) {
		t.Errorf("%+v", iv)
	}
	if again := MedianCI(vs, 7); again != iv {
		t.Errorf("not repeatable: %+v vs %+v", again, iv)
	}
	if one := MedianCI([]float64{5}, 1); one.Lo != 5 || one.Hi != 5 {
		t.Errorf("%+v", one)
	}
}

func TestMedianDiffCI(t *testing.T) {
	a, same, slower := noisy(1, 10, 1000), noisy(2, 10, 1000), noisy(3, 10, 1250)
	if d := MedianDiffCI(a, same, 7); d.Excludes(0) {
		t.Errorf("same distribution judged different: %+v", d)
	}
	d := MedianDiffCI(a, slower, 7)
	if !d.Excludes(0) || d.Lo <= 0 || d.Value < 150 || d.Value > 350 {
		t.Errorf("shifted by 250: %+v", d)
	}
}
