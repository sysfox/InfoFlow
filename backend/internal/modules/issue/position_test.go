package issue

import (
	"strings"
	"testing"
)

func assertValidPos(t *testing.T, pos string) {
	t.Helper()
	if pos == "" {
		t.Fatal("position must be non-empty")
	}
	if pos[len(pos)-1] == '0' {
		t.Fatalf("position %q must not end in '0'", pos)
	}
	for i := 0; i < len(pos); i++ {
		if posDigitIndex(pos[i]) < 0 {
			t.Fatalf("position %q contains non-base62 char %q at index %d", pos, pos[i], i)
		}
	}
}

func TestPositionBetweenBasics(t *testing.T) {
	first := PositionBetween("", "")
	assertValidPos(t, first)

	before := PositionBetween("", first)
	assertValidPos(t, before)
	if !(before < first) {
		t.Fatalf("expected %q < %q", before, first)
	}

	after := PositionBetween(first, "")
	assertValidPos(t, after)
	if !(first < after) {
		t.Fatalf("expected %q < %q", first, after)
	}

	mid := PositionBetween(first, after)
	assertValidPos(t, mid)
	if !(first < mid && mid < after) {
		t.Fatalf("expected %q < %q < %q", first, mid, after)
	}
}

func TestPositionBetweenSpecificEdges(t *testing.T) {
	cases := []struct {
		prev string
		next string
	}{
		{"0", "1"},
		{"1", "2"},
		{"9", "A"},
		{"Z", "a"},
		{"y", "z"},
		{"1z", "2"},
		{"a", "a1"},
		{"a", "a0V"},
		{"a0", "a0V"},
		{"1V", "2"},
		{"", "1"},
		{"", "0V"},
		{"", "001"},
		{"z", ""},
		{"zz", ""},
		{"0z", ""},
		{"a0", ""},
	}
	for _, tc := range cases {
		got := PositionBetween(tc.prev, tc.next)
		assertValidPos(t, got)
		if tc.prev != "" && !(tc.prev < got) {
			t.Errorf("PositionBetween(%q, %q) = %q: want prev < got", tc.prev, tc.next, got)
		}
		if tc.next != "" && !(got < tc.next) {
			t.Errorf("PositionBetween(%q, %q) = %q: want got < next", tc.prev, tc.next, got)
		}
	}
}

func TestPositionBetweenRepeatedFrontInsertions(t *testing.T) {
	const n = 250
	keys := make([]string, 0, n+1)
	cur := PositionBetween("", "")
	assertValidPos(t, cur)
	keys = append(keys, cur)

	for i := range n {
		prev := PositionBetween("", cur)
		assertValidPos(t, prev)
		if !(prev < cur) {
			t.Fatalf("front iter %d: expected %q < %q", i, prev, cur)
		}
		if NeedsRebalance(prev) {
			t.Fatalf("front iter %d: unexpected rebalance length %d for %q", i, len(prev), prev)
		}
		keys = append(keys, prev)
		cur = prev
	}

	// keys were collected in reverse order.
	for i := len(keys) - 1; i > 0; i-- {
		if !(keys[i] < keys[i-1]) {
			t.Fatalf("keys not strictly ordered at %d: %q vs %q", i, keys[i], keys[i-1])
		}
	}
}

func TestPositionBetweenRepeatedBackInsertions(t *testing.T) {
	const n = 250
	keys := make([]string, 0, n+1)
	cur := PositionBetween("", "")
	assertValidPos(t, cur)
	keys = append(keys, cur)

	for i := range n {
		next := PositionBetween(cur, "")
		assertValidPos(t, next)
		if !(cur < next) {
			t.Fatalf("back iter %d: expected %q < %q", i, cur, next)
		}
		if NeedsRebalance(next) {
			t.Fatalf("back iter %d: unexpected rebalance length %d for %q", i, len(next), next)
		}
		keys = append(keys, next)
		cur = next
	}

	for i := 1; i < len(keys); i++ {
		if !(keys[i-1] < keys[i]) {
			t.Fatalf("keys not strictly ordered at %d: %q vs %q", i, keys[i-1], keys[i])
		}
	}
}

func TestPositionBetweenRepeatedMiddleInsertions(t *testing.T) {
	// Repeatedly insert between a fixed left anchor and the newly inserted key
	// (worst-case depth growth for fractional indexing).
	left := "A"
	right := "B"
	const n = 250
	for i := range n {
		mid := PositionBetween(left, right)
		assertValidPos(t, mid)
		if !(left < mid && mid < right) {
			t.Fatalf("mid iter %d: expected %q < %q < %q", i, left, mid, right)
		}
		right = mid
	}

	if !NeedsRebalance(right) {
		t.Logf("after %d worst-case middle insertions, len=%d", n, len(right))
	}

	// Repeatedly insert between the previous midpoint and right (alternating).
	l, r := "U", "V"
	for i := range n {
		mid := PositionBetween(l, r)
		assertValidPos(t, mid)
		if !(l < mid && mid < r) {
			t.Fatalf("alt mid iter %d: expected %q < %q < %q", i, l, mid, r)
		}
		if i%2 == 0 {
			l = mid
		} else {
			r = mid
		}
	}
}

func TestInitialPositions(t *testing.T) {
	if got := InitialPositions(0); len(got) != 0 {
		t.Fatalf("expected empty slice for 0, got %v", got)
	}
	if got := InitialPositions(-5); len(got) != 0 {
		t.Fatalf("expected empty slice for -5, got %v", got)
	}

	for _, count := range []int{1, 2, 5, 10, 61, 62, 100, 500, 1000} {
		keys := InitialPositions(count)
		if len(keys) != count {
			t.Fatalf("count=%d: got %d keys", count, len(keys))
		}
		for i, k := range keys {
			assertValidPos(t, k)
			if i > 0 && !(keys[i-1] < k) {
				t.Fatalf("count=%d: keys[%d]=%q not < keys[%d]=%q", count, i-1, keys[i-1], i, k)
			}
		}
		// Verify we can insert before, between, and after every key.
		before := PositionBetween("", keys[0])
		if !(before < keys[0]) {
			t.Fatalf("count=%d: before %q not < %q", count, before, keys[0])
		}
		after := PositionBetween(keys[len(keys)-1], "")
		if !(keys[len(keys)-1] < after) {
			t.Fatalf("count=%d: after %q not > %q", count, after, keys[len(keys)-1])
		}
		if count > 1 {
			mid := PositionBetween(keys[count/2-1], keys[count/2])
			if !(keys[count/2-1] < mid && mid < keys[count/2]) {
				t.Fatalf("count=%d: mid %q not between %q and %q", count, mid, keys[count/2-1], keys[count/2])
			}
		}
	}
}

func TestNeedsRebalance(t *testing.T) {
	if NeedsRebalance(strings.Repeat("a", 64)) {
		t.Fatal("length 64 should not need rebalance")
	}
	if !NeedsRebalance(strings.Repeat("a", 65)) {
		t.Fatal("length 65 should need rebalance")
	}
}
