package ota

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver represents a strict three-part semantic version (MAJOR.MINOR.PATCH).
type Semver struct {
	Major int
	Minor int
	Patch int
}

// ParseSemver parses a strict X.Y.Z version string (with optional leading 'v').
func ParseSemver(raw string) (Semver, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if s == "" {
		return Semver{}, false
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, false
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" {
			return Semver{}, false
		}
		for _, ch := range p {
			if ch < '0' || ch > '9' {
				return Semver{}, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return Semver{}, false
		}
		nums[i] = n
	}
	return Semver{Major: nums[0], Minor: nums[1], Patch: nums[2]}, true
}

// CompareSemver compares two strict X.Y.Z versions (-1 if a < b, 0 if equal, 1 if a > b).
func CompareSemver(a, b string) (int, error) {
	sa, ok := ParseSemver(a)
	if !ok {
		return 0, fmt.Errorf("invalid semver %q", a)
	}
	sb, ok := ParseSemver(b)
	if !ok {
		return 0, fmt.Errorf("invalid semver %q", b)
	}
	switch {
	case sa.Major != sb.Major:
		if sa.Major < sb.Major {
			return -1, nil
		}
		return 1, nil
	case sa.Minor != sb.Minor:
		if sa.Minor < sb.Minor {
			return -1, nil
		}
		return 1, nil
	case sa.Patch != sb.Patch:
		if sa.Patch < sb.Patch {
			return -1, nil
		}
		return 1, nil
	default:
		return 0, nil
	}
}

// IsNewer reports whether candidate is strictly newer than current.
// Returns false if either version cannot be parsed as strict X.Y.Z.
func IsNewer(candidate, current string) bool {
	cmp, err := CompareSemver(candidate, current)
	if err != nil {
		return false
	}
	return cmp > 0
}
