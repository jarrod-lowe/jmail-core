package main

import (
	"fmt"
	"strconv"
	"strings"
)

// semver is a parsed vMAJOR.MINOR.PATCH[-prerelease][+build] version. It is
// the small subset of golang.org/x/mod/semver this program needs, written out
// because the generated tree may depend on nothing but the standard library.
type semver struct {
	major, minor, patch uint64
	pre                 []string // dot-separated pre-release identifiers
}

func parseSemver(v string) (semver, error) {
	bad := fmt.Errorf("%q is not a version like v1.2.3", v)
	if !strings.HasPrefix(v, "v") {
		return semver{}, bad
	}
	rest, _, _ := strings.Cut(v[1:], "+") // build metadata never affects order
	core, pre, hasPre := strings.Cut(rest, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return semver{}, bad
	}
	var n [3]uint64
	for i, p := range parts {
		x, err := strconv.ParseUint(p, 10, 64)
		if err != nil {
			return semver{}, bad
		}
		n[i] = x
	}
	s := semver{major: n[0], minor: n[1], patch: n[2]}
	if hasPre {
		if pre == "" {
			return semver{}, bad
		}
		s.pre = strings.Split(pre, ".")
	}
	return s, nil
}

// compareVersions returns -1, 0 or 1 as a is lower than, equal to or higher
// than b, following semver precedence (a pre-release is lower than its
// release; build metadata is ignored).
func compareVersions(a, b string) (int, error) {
	x, err := parseSemver(a)
	if err != nil {
		return 0, err
	}
	y, err := parseSemver(b)
	if err != nil {
		return 0, err
	}
	for _, p := range [][2]uint64{{x.major, y.major}, {x.minor, y.minor}, {x.patch, y.patch}} {
		if p[0] != p[1] {
			if p[0] < p[1] {
				return -1, nil
			}
			return 1, nil
		}
	}
	switch {
	case len(x.pre) == 0 && len(y.pre) == 0:
		return 0, nil
	case len(x.pre) == 0:
		return 1, nil
	case len(y.pre) == 0:
		return -1, nil
	}
	for i := 0; i < len(x.pre) && i < len(y.pre); i++ {
		if c := comparePre(x.pre[i], y.pre[i]); c != 0 {
			return c, nil
		}
	}
	switch {
	case len(x.pre) < len(y.pre):
		return -1, nil
	case len(x.pre) > len(y.pre):
		return 1, nil
	}
	return 0, nil
}

// comparePre orders two pre-release identifiers: numeric ones by value and
// below alphanumeric ones, which compare as text.
func comparePre(a, b string) int {
	an, aErr := strconv.ParseUint(a, 10, 64)
	bn, bErr := strconv.ParseUint(b, 10, 64)
	switch {
	case aErr == nil && bErr == nil:
		if an < bn {
			return -1
		} else if an > bn {
			return 1
		}
		return 0
	case aErr == nil:
		return -1
	case bErr == nil:
		return 1
	}
	return strings.Compare(a, b)
}
