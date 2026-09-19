package metrics

import "testing"

func TestSummarize(t *testing.T) {
	s := Summarize([]float64{5, 1, 4, 2, 3})
	if s.Count != 5 || s.Min != 1 || s.P50 != 3 || s.Max != 5 || s.P99 != 5 || s.Mean != 3 {
		t.Errorf("%+v", s)
	}
	if Summarize(nil).Count != 0 {
		t.Error("empty")
	}
}

func TestCollector(t *testing.T) {
	var c Collector
	c.Add("b", 2)
	c.AddAll("a", []float64{1, 3})
	set := c.Set()
	if set["a"].Count != 2 || set["a"].Mean != 2 || set["b"].Max != 2 {
		t.Errorf("%+v", set)
	}
	if n := c.Names(); len(n) != 2 || n[0] != "a" {
		t.Errorf("%v", n)
	}
	if n := set.Names(); n[1] != "b" {
		t.Errorf("%v", n)
	}
}
