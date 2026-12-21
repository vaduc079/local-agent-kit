package shared

import (
	"fmt"
	"math"
	"strconv"
	"time"
)

const maxDurationCount int64 = 9_999_999_999

type durationUnit struct {
	suffix   string
	millis   int64
	duration time.Duration
}

// Largest unit first: encoding picks the first exact fit.
var durationUnits = []durationUnit{
	{suffix: "d", millis: 86_400_000, duration: 24 * time.Hour},
	{suffix: "h", millis: 3_600_000, duration: time.Hour},
	{suffix: "m", millis: 60_000, duration: time.Minute},
	{suffix: "s", millis: 1_000, duration: time.Second},
	{suffix: "ms", millis: 1, duration: time.Millisecond},
}

// ParseDurationArg parses ^[1-9][0-9]{0,9}(ms|s|m|h|d)$ into a positive time.Duration.
// Returns an error if the format is invalid or the value overflows time.Duration.
func ParseDurationArg(s string) (time.Duration, error) {
	if len(s) < 2 || s[0] < '1' || s[0] > '9' {
		return 0, fmt.Errorf("invalid duration %q: expected a positive integer followed by ms, s, m, h, or d", s)
	}
	i := 1
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 10 {
		return 0, fmt.Errorf("invalid duration %q: count exceeds 10 digits", s)
	}

	unitStr := s[i:]
	var unit time.Duration
	for _, u := range durationUnits {
		if u.suffix == unitStr {
			unit = u.duration
			break
		}
	}
	if unit == 0 {
		return 0, fmt.Errorf("invalid duration %q: expected a positive integer followed by ms, s, m, h, or d", s)
	}

	n, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q: %w", s, err)
	}
	if n > int64(math.MaxInt64)/int64(unit) {
		return 0, fmt.Errorf("invalid duration %q: overflows maximum duration", s)
	}
	return time.Duration(n) * unit, nil
}

// FormatDurationArg encodes a positive duration into the largest exact unit (d, h, m, s, ms).
func FormatDurationArg(d time.Duration) string {
	total := d.Milliseconds()
	for _, u := range durationUnits {
		if total%u.millis == 0 && total/u.millis <= maxDurationCount {
			return strconv.FormatInt(total/u.millis, 10) + u.suffix
		}
	}
	return strconv.FormatInt(total, 10) + "ms"
}
