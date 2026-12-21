package cnmt

import (
	"fmt"
	"strconv"
	"strings"
)

// SystemVersion uses the public major, minor and micro fields of the CNMT
// version. The low 16 bits identify internal revisions not reported by NXKit.
type SystemVersion uint32

func (v SystemVersion) String() string {
	return fmt.Sprintf("%d.%d.%d", v>>26, v>>20&63, v>>16&15)
}

func ParseSystemVersion(s string) (SystemVersion, bool) {
	fields := strings.Split(s, ".")
	if len(fields) != 3 {
		return 0, false
	}
	var v SystemVersion
	for i, width := range []int{6, 6, 4} {
		n, err := strconv.ParseUint(fields[i], 10, width)
		if err != nil {
			return 0, false
		}
		v = v<<width | SystemVersion(n)
	}
	return v << 16, true
}
