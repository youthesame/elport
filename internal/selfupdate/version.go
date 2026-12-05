package selfupdate

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

var prereleaseOrder = []string{"alpha", "beta", "rc"}

type Version struct {
	Major, Minor, Patch int
	Pre                 string
	PreN                int
}

func (v Version) String() string {
	s := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += fmt.Sprintf("-%s.%d", v.Pre, v.PreN)
	}
	return s
}

func (v Version) Compare(o Version) int {
	if c := cmp.Or(cmp.Compare(v.Major, o.Major), cmp.Compare(v.Minor, o.Minor), cmp.Compare(v.Patch, o.Patch)); c != 0 {
		return c
	}
	switch {
	case v.Pre == "" && o.Pre == "":
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	return cmp.Or(cmp.Compare(slices.Index(prereleaseOrder, v.Pre), slices.Index(prereleaseOrder, o.Pre)), cmp.Compare(v.PreN, o.PreN))
}

func parseNum(s string) (int, bool) {
	if s == "" || len(s) > 9 || (len(s) > 1 && s[0] == '0') || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

func ParseTag(raw string) (Version, error) {
	bad := fmt.Errorf("invalid release version %q (want vX.Y.Z or vX.Y.Z-alpha|beta|rc.N)", raw)
	core, pre, hasPre := strings.Cut(strings.TrimPrefix(raw, "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return Version{}, bad
	}
	var v Version
	var ok [3]bool
	v.Major, ok[0] = parseNum(parts[0])
	v.Minor, ok[1] = parseNum(parts[1])
	v.Patch, ok[2] = parseNum(parts[2])
	if !ok[0] || !ok[1] || !ok[2] {
		return Version{}, bad
	}
	if hasPre {
		ident, num, found := strings.Cut(pre, ".")
		n, numOK := parseNum(num)
		if !found || !numOK || !slices.Contains(prereleaseOrder, ident) {
			return Version{}, bad
		}
		v.Pre, v.PreN = ident, n
	}
	if v.Major == 0 && v.Minor == 0 {
		return Version{}, fmt.Errorf("%s is an unreleased snapshot version", v)
	}
	if v.Major == 0 && v.Minor == 1 {
		return Version{}, fmt.Errorf("%s belongs to the legacy Python line; self-update supports v0.2.0 and later", v)
	}
	return v, nil
}
