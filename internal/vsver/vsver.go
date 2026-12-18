// Package vsver parses and compares Vintage Story style versions
// ("1.22.7", "2.0.0-rc.1", "v1.0.0-pre.8"). They are semver-like but mod
// authors are not always strict, so parsing is lenient.
package vsver

import (
	"strconv"
	"strings"
)

type Version struct {
	Raw  string
	Nums []int
	Pre  []string // prerelease identifiers, e.g. ["rc", "1"]
	ok   bool
}

func Parse(s string) Version {
	v := Version{Raw: s}
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if i := strings.IndexByte(s, '+'); i >= 0 {
		s = s[:i]
	}
	core, pre, hasPre := strings.Cut(s, "-")
	if core == "" {
		return v
	}
	for _, p := range strings.Split(core, ".") {
		n, err := strconv.Atoi(p)
		if err != nil {
			return v
		}
		v.Nums = append(v.Nums, n)
	}
	if hasPre && pre != "" {
		v.Pre = strings.Split(pre, ".")
	}
	v.ok = true
	return v
}

func (v Version) Valid() bool        { return v.ok }
func (v Version) IsPrerelease() bool { return len(v.Pre) > 0 }

// MinorKey returns "major.minor" (e.g. "1.22"), or "" if unparseable.
func (v Version) MinorKey() string {
	if !v.ok || len(v.Nums) < 2 {
		return ""
	}
	return strconv.Itoa(v.Nums[0]) + "." + strconv.Itoa(v.Nums[1])
}

// IsPrerelease reports whether a raw version string carries a prerelease tag.
func IsPrerelease(s string) bool { return Parse(s).IsPrerelease() }

// Compare returns -1, 0 or 1. Unparseable versions sort below parseable ones
// and are compared as strings amongst themselves.
func Compare(a, b string) int {
	va, vb := Parse(a), Parse(b)
	switch {
	case !va.ok && !vb.ok:
		return strings.Compare(a, b)
	case !va.ok:
		return -1
	case !vb.ok:
		return 1
	}
	n := max(len(va.Nums), len(vb.Nums))
	for i := 0; i < n; i++ {
		x, y := at(va.Nums, i), at(vb.Nums, i)
		if x != y {
			return cmpInt(x, y)
		}
	}
	// A release outranks any prerelease of the same core version.
	switch {
	case len(va.Pre) == 0 && len(vb.Pre) == 0:
		return 0
	case len(va.Pre) == 0:
		return 1
	case len(vb.Pre) == 0:
		return -1
	}
	for i := 0; i < min(len(va.Pre), len(vb.Pre)); i++ {
		if c := comparePreIdent(va.Pre[i], vb.Pre[i]); c != 0 {
			return c
		}
	}
	return cmpInt(len(va.Pre), len(vb.Pre))
}

// comparePreIdent follows semver: numeric < alphanumeric, numerics compare
// numerically. "dev" < "pre" < "rc" falls out of lexical ordering.
func comparePreIdent(a, b string) int {
	na, ea := strconv.Atoi(a)
	nb, eb := strconv.Atoi(b)
	switch {
	case ea == nil && eb == nil:
		return cmpInt(na, nb)
	case ea == nil:
		return -1
	case eb == nil:
		return 1
	}
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}

func at(s []int, i int) int {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
