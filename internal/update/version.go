package update

import (
	"strconv"
	"strings"
)

// Version is a release number such as 1.2.3.
type Version [3]int

// ParseVersion reads "1.2.3" or "v1.2.3". Anything else, such as a hand-built "dev", isn't one.
func ParseVersion(text string) (Version, bool) {
	var v Version
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(text), "v"), ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 1_000_000 || strconv.Itoa(n) != part {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func (v Version) String() string {
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2])
}

// Newer reports whether v comes after other.
func (v Version) Newer(other Version) bool {
	for i := range v {
		if v[i] != other[i] {
			return v[i] > other[i]
		}
	}
	return false
}
