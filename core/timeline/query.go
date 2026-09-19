package timeline

// Occurrence selects which event(s) an oracle anchors on (design §16).
type Occurrence struct {
	Mode string // "first" (default), "latest", "all", "nth"
	N    int    // 1-based, for "nth"
}

// Events returns the events named name, in timeline order.
func Events(recs []Record, name string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == KindEvent && r.Name == name {
			out = append(out, r)
		}
	}
	return out
}

// Samples returns the samples named name, in timeline order.
func Samples(recs []Record, name string) []Record {
	var out []Record
	for _, r := range recs {
		if r.Kind == KindSample && r.Name == name {
			out = append(out, r)
		}
	}
	return out
}

// Select applies an Occurrence to a list of events. It returns nil when the
// selection cannot be satisfied (e.g. nth beyond the end).
func Select(events []Record, occ Occurrence) []Record {
	if len(events) == 0 {
		return nil
	}
	switch occ.Mode {
	case "", "first":
		return events[:1]
	case "latest":
		return events[len(events)-1:]
	case "all":
		return events
	case "nth":
		if occ.N < 1 || occ.N > len(events) {
			return nil
		}
		return events[occ.N-1 : occ.N]
	}
	return nil
}

// FirstAfter returns the first event named name with t_ns strictly greater
// than after, and whether one exists.
func FirstAfter(recs []Record, name string, after int64) (Record, bool) {
	for _, r := range recs {
		if r.Kind == KindEvent && r.Name == name && r.TNs > after {
			return r, true
		}
	}
	return Record{}, false
}
