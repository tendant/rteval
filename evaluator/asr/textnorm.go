package asr

import (
	"regexp"
	"strings"
	"unicode"
)

// Normalize lowercases, strips punctuation (keeping letters, digits and
// intra-token apostrophes) and collapses whitespace. It is deliberately
// simple: number spelling, currency and abbreviations are not unified, so
// references should be written the way the target is expected to format
// them. The one exception is a.m./p.m., which one recogniser writes both
// as "3 PM" and "3 p.m." (gpt-4o-transcribe, 2026-12-08).
func Normalize(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	s = meridiem.ReplaceAllString(s, "${1}m")
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'':
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// meridiem matches "a.m." and "p.m." in any case, with or without the
// last full stop or a space before the m.
var meridiem = regexp.MustCompile(`(?i)\b([ap])\. ?m\b\.?`)

// Words tokenises a normalised string.
func Words(s string) []string { return strings.Fields(Normalize(s)) }

// Alnum keeps only letters and digits, lowercased: the comparison key for
// entities such as "$1,520.35" vs "$1520.35" or "4 9 3 8 1 7" vs "493817".
func Alnum(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// EditOps counts substitutions, deletions and insertions transforming ref
// into hyp (Levenshtein with backtrace over generic tokens).
type EditOps struct {
	Sub, Del, Ins int
}

// Distance returns the edit operations and total distance.
func (e EditOps) Distance() int { return e.Sub + e.Del + e.Ins }

// Levenshtein computes edit operations between two token sequences.
func Levenshtein[T comparable](ref, hyp []T) EditOps {
	n, m := len(ref), len(hyp)
	// d[i][j] = distance between ref[:i] and hyp[:j].
	d := make([][]int, n+1)
	for i := range d {
		d[i] = make([]int, m+1)
		d[i][0] = i
	}
	for j := 0; j <= m; j++ {
		d[0][j] = j
	}
	for i := 1; i <= n; i++ {
		for j := 1; j <= m; j++ {
			cost := 1
			if ref[i-1] == hyp[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
		}
	}
	// Backtrace.
	var ops EditOps
	i, j := n, m
	for i > 0 || j > 0 {
		switch {
		case i > 0 && j > 0 && ref[i-1] == hyp[j-1] && d[i][j] == d[i-1][j-1]:
			i, j = i-1, j-1
		case i > 0 && j > 0 && d[i][j] == d[i-1][j-1]+1:
			ops.Sub++
			i, j = i-1, j-1
		case i > 0 && d[i][j] == d[i-1][j]+1:
			ops.Del++
			i--
		default:
			ops.Ins++
			j--
		}
	}
	return ops
}

// Rate is distance divided by reference length; an empty reference with a
// non-empty hypothesis is rate 1.
func Rate(ops EditOps, refLen int) float64 {
	if refLen == 0 {
		if ops.Distance() == 0 {
			return 0
		}
		return 1
	}
	return float64(ops.Distance()) / float64(refLen)
}
