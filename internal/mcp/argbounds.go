package mcp

import (
	"fmt"
	"math"
	"strconv"
)

type argBound struct {
	name          string
	def, min, max int
}

// boundedInt checks the original number before narrowing it to a machine int.
func boundedInt(args map[string]any, b argBound) (int, error) {
	if _, ok := args[b.name]; !ok {
		if b.def < b.min || b.def > b.max {
			return 0, fmt.Errorf("%s required (%d-%d)", b.name, b.min, b.max)
		}
		return b.def, nil
	}
	n := getFloat64(args, b.name, math.NaN())
	if n != math.Trunc(n) || n < float64(b.min) || n > float64(b.max) {
		return 0, fmt.Errorf("%s must be between %d and %d, got %s", b.name, b.min, b.max, strconv.FormatFloat(n, 'f', -1, 64))
	}
	return int(n), nil
}
