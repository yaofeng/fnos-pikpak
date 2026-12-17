package cscontract

import (
	"strconv"
	"strings"
)

// CompareVersions compares two versions of the form [v]major.minor[.patch][-build].
// It returns -1, 0 or 1 when a is less than, equal to or greater than b. The
// second result is false when either version is malformed; a malformed version
// never compares as at least anything.
func CompareVersions(a, b string) (int, bool) {
	av, ok := parseVersion(a)
	if !ok {
		return 0, false
	}
	bv, ok := parseVersion(b)
	if !ok {
		return 0, false
	}
	for i := range av {
		if av[i] < bv[i] {
			return -1, true
		}
		if av[i] > bv[i] {
			return 1, true
		}
	}
	return 0, true
}

// VersionAtLeast reports whether current is a valid version >= minimum.
func VersionAtLeast(current, minimum string) bool {
	cmp, ok := CompareVersions(current, minimum)
	return ok && cmp >= 0
}

func parseVersion(raw string) ([3]int, bool) {
	var out [3]int
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if i := strings.IndexByte(s, '-'); i >= 0 {
		s = s[:i]
	}
	parts := strings.Split(s, ".")
	if len(parts) < 2 || len(parts) > 3 {
		return out, false
	}
	for i, p := range parts {
		if p == "" {
			return out, false
		}
		for _, r := range p {
			if r < '0' || r > '9' {
				return out, false
			}
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return out, false
		}
		out[i] = n
	}
	return out, true
}