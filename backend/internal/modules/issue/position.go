package issue

import (
	"math"
	"strings"
)

const (
	// posAlphabet is ASCII-sorted base-62: '0'-'9' (48-57), 'A'-'Z' (65-90), 'a'-'z' (97-122).
	// Lexicographical byte order in Go and PostgreSQL COLLATE "C" matches index order.
	posAlphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	posBase     = len(posAlphabet) // 62
	posMidDigit = posBase / 2      // 31 -> 'V'
	maxPosLen   = 64
)

func posDigitIndex(b byte) int {
	switch {
	case b >= '0' && b <= '9':
		return int(b - '0')
	case b >= 'A' && b <= 'Z':
		return int(b-'A') + 10
	case b >= 'a' && b <= 'z':
		return int(b-'a') + 36
	default:
		return -1
	}
}

// NeedsRebalance reports whether a fractional position key has grown long enough
// that its column should be re-indexed with InitialPositions.
func NeedsRebalance(pos string) bool {
	return len(pos) > maxPosLen
}

// PositionBetween returns a non-empty base-62 key strictly satisfying prev < key < next
// in ASCII / COLLATE "C" lexicographical order.
//
//   - Both empty: returns "V" (midpoint of the alphabet).
//   - Empty prev: returns a key strictly less than next (front insertion).
//   - Empty next: returns a key strictly greater than prev (back insertion).
//
// Generated keys never end in '0', which preserves the invariant that another key
// can always be generated strictly before or between any two valid keys.
func PositionBetween(prev, next string) string {
	if prev == "" && next == "" {
		return string(posAlphabet[posMidDigit])
	}
	if prev == "" {
		return positionBefore(next)
	}
	if next == "" {
		return positionAfter(prev)
	}
	if prev >= next {
		// Degenerate/invalid ordering: return a key after prev rather than panicking.
		return positionAfter(prev)
	}

	var out strings.Builder
	out.Grow(max(len(prev), len(next)) + 2)

	nextUnbounded := false
	for i := 0; ; i++ {
		p := 0
		if i < len(prev) {
			if d := posDigitIndex(prev[i]); d >= 0 {
				p = d
			}
		}

		n := posBase
		if !nextUnbounded && i < len(next) {
			if d := posDigitIndex(next[i]); d >= 0 {
				n = d
			}
		}

		if p == n {
			if !nextUnbounded && i >= len(prev) && i >= len(next) {
				// Only reachable if next equals prev plus trailing '0's (violates invariant).
				return prev + string(posAlphabet[posMidDigit])
			}
			out.WriteByte(posAlphabet[p])
			continue
		}

		if n-p == 1 {
			out.WriteByte(posAlphabet[p])
			nextUnbounded = true
			continue
		}

		mid := p + (n-p)/2
		out.WriteByte(posAlphabet[mid])
		return out.String()
	}
}

// positionBefore returns a key strictly < next that does not end in '0'.
// Steps down by 1 when possible to keep repeated front insertions compact.
func positionBefore(next string) string {
	for i := 0; i < len(next); i++ {
		d := posDigitIndex(next[i])
		if d < 0 {
			d = 0
		}
		if d == 0 {
			continue
		}
		if d == 1 {
			return next[:i] + "0" + string(posAlphabet[posMidDigit])
		}
		return next[:i] + string(posAlphabet[d-1])
	}
	// next is empty or consists solely of '0's; no non-empty base-62 string is strictly smaller.
	return ""
}

// positionAfter returns a key strictly > prev that does not end in '0'.
// Steps up by 1 when possible to keep repeated back insertions compact.
func positionAfter(prev string) string {
	for i := 0; i < len(prev); i++ {
		d := posDigitIndex(prev[i])
		if d < 0 {
			d = 0
		}
		if d < posBase-1 {
			return prev[:i] + string(posAlphabet[d+1])
		}
	}
	// Every digit in prev is 'z'.
	return prev + string(posAlphabet[posMidDigit])
}

// InitialPositions returns count evenly spaced, strictly sorted base-62 keys.
// Generated keys never end in '0' and leave generous headroom between neighbors.
func InitialPositions(count int) []string {
	if count <= 0 {
		return []string{}
	}
	if count == 1 {
		return []string{string(posAlphabet[posMidDigit])}
	}

	// Keys of fixed width w whose last digit is in [1..61] (never '0') give
	// total = 62^(w-1) * 61 distinct, strictly lexicographically ordered keys.
	// Choose w so total >= count*2 (guarantees room at both ends and between items).
	base := uint64(posBase)
	lastCount := uint64(posBase - 1) // 61
	target := uint64(count) * 2
	width := 1
	total := lastCount
	for total < target && total <= math.MaxUint64/base {
		width++
		total *= base
	}

	keys := make([]string, count)
	denom := uint64(count + 1)
	buf := make([]byte, width)

	var prevIdx uint64
	hasPrev := false
	for i := range count {
		idx := uint64(i+1) * total / denom
		if hasPrev && idx <= prevIdx {
			idx = prevIdx + 1
		}
		if idx >= total {
			idx = total - 1
		}
		prevIdx = idx
		hasPrev = true

		buf[width-1] = posAlphabet[1+idx%lastCount]
		rest := idx / lastCount
		for pos := width - 2; pos >= 0; pos-- {
			buf[pos] = posAlphabet[rest%base]
			rest /= base
		}
		keys[i] = string(buf)
	}
	return keys
}
