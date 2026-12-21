package shared

import "fmt"

const (
	MinTimestampMicros int64 = 0
	// MaxTimestampMicros is 2255-06-05T23:47:34.740991Z (2^53 - 1), matching JS Number.MAX_SAFE_INTEGER.
	MaxTimestampMicros int64 = 9007199254740991

	usPerSec int64 = 1_000_000
	usPerDay int64 = 86_400 * usPerSec
	maxSec   int64 = MaxTimestampMicros / usPerSec
)

type TimeParseError struct {
	Input   string
	Message string
}

func (e *TimeParseError) Error() string {
	return e.Message
}

// ParseTimestamp validates strict ISO 8601:
// ^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,6}))?(Z|[+-]\d{2}:\d{2})$
// Checks proleptic Gregorian calendar, h/m/s bounds, offset bounds, overflow, and [0, MaxTimestampMicros].
func ParseTimestamp(input string) (int64, error) {
	bad := func(msg string) (int64, error) {
		return 0, &TimeParseError{Input: input, Message: msg}
	}
	const formatErr = "expected ISO 8601 with up to 6 fractional digits and a UTC offset"

	// Minimum length: YYYY-MM-DDTHH:MM:SSZ (20 bytes).
	if len(input) < 20 {
		return bad(formatErr)
	}
	if input[4] != '-' || input[7] != '-' || input[10] != 'T' || input[13] != ':' || input[16] != ':' {
		return bad(formatErr)
	}

	y, ok := parseDigits(input[0:4])
	mo, ok2 := parseDigits(input[5:7])
	d, ok3 := parseDigits(input[8:10])
	h, ok4 := parseDigits(input[11:13])
	mi, ok5 := parseDigits(input[14:16])
	s, ok6 := parseDigits(input[17:19])
	if !(ok && ok2 && ok3 && ok4 && ok5 && ok6) {
		return bad(formatErr)
	}

	pos := 19
	var frac int64
	if pos < len(input) && input[pos] == '.' {
		pos++
		start := pos
		for pos < len(input) && isASCIIDigit(input[pos]) {
			pos++
		}
		fracLen := pos - start
		if fracLen < 1 || fracLen > 6 {
			return bad(formatErr)
		}
		v, _ := parseDigits(input[start:pos])
		for range 6 - fracLen {
			v *= 10
		}
		frac = v
	}

	zone := input[pos:]
	var offsetSign int64
	var oh, om int64
	switch {
	case zone == "Z":
	case len(zone) == 6 && (zone[0] == '+' || zone[0] == '-') && zone[3] == ':':
		var okH, okM bool
		oh, okH = parseDigits(zone[1:3])
		om, okM = parseDigits(zone[4:6])
		if !okH || !okM {
			return bad(formatErr)
		}
		if zone[0] == '-' {
			offsetSign = -1
		} else {
			offsetSign = 1
		}
	default:
		return bad(formatErr)
	}

	if mo < 1 || mo > 12 || d < 1 || d > daysInMonth(y, mo) {
		return bad("invalid date")
	}
	if h > 23 || mi > 59 || s > 59 {
		return bad("invalid time")
	}
	if oh > 23 || om > 59 {
		return bad("invalid UTC offset")
	}

	offsetSec := offsetSign * (oh*3600 + om*60)
	sec := daysFromCivil(y, mo, d)*86_400 + h*3600 + mi*60 + s - offsetSec
	// Check bounds in seconds before multiplying to avoid any overflow on far dates/offsets.
	if sec < 0 || sec > maxSec {
		return bad("outside the supported range 1970-01-01 to 2255-06-05 UTC")
	}
	us := sec*usPerSec + frac
	if us < MinTimestampMicros || us > MaxTimestampMicros {
		return bad("outside the supported range 1970-01-01 to 2255-06-05 UTC")
	}
	return us, nil
}

// FormatTimestamp formats epoch microseconds as YYYY-MM-DDTHH:MM:SS.ffffffZ.
func FormatTimestamp(us int64) string {
	days := us / usPerDay
	rem := us - days*usPerDay
	y, m, d := civilFromDays(days)
	sec := rem / usPerSec
	usec := rem - sec*usPerSec
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:%02d.%06dZ",
		y, m, d, sec/3600, (sec%3600)/60, sec%60, usec)
}

// IsCanonicalTimestamp reports whether s parses cleanly AND FormatTimestamp(us) == s.
func IsCanonicalTimestamp(s string) bool {
	us, err := ParseTimestamp(s)
	return err == nil && FormatTimestamp(us) == s
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func parseDigits(s string) (int64, bool) {
	if len(s) == 0 {
		return 0, false
	}
	var n int64
	for i := range len(s) {
		b := s[i]
		if !isASCIIDigit(b) {
			return 0, false
		}
		n = n*10 + int64(b-'0')
	}
	return n, true
}

func daysInMonth(y, m int64) int64 {
	switch m {
	case 2:
		if y%4 == 0 && (y%100 != 0 || y%400 == 0) {
			return 29
		}
		return 28
	case 4, 6, 9, 11:
		return 30
	default:
		return 31
	}
}

// daysFromCivil returns days since 1970-01-01 for a proleptic Gregorian date (Hinnant's algorithm).
func daysFromCivil(y, m, d int64) int64 {
	yy := y
	if m <= 2 {
		yy--
	}
	// Floor division so year 0000 (yy = -1) maps to era -1, yoe 399.
	era := yy / 400
	if yy < 0 && yy%400 != 0 {
		era--
	}
	yoe := yy - era*400
	var adj int64 = 9
	if m > 2 {
		adj = -3
	}
	doy := (153*(m+adj)+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func civilFromDays(z0 int64) (y, m, d int64) {
	z := z0 + 719468
	era := z / 146097
	if z < 0 && z%146097 != 0 {
		era--
	}
	doe := z - era*146097
	yoe := (doe - doe/1460 + doe/36524 - doe/146096) / 365
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	mp := (5*doy + 2) / 153
	d = doy - (153*mp+2)/5 + 1
	if mp < 10 {
		m = mp + 3
	} else {
		m = mp - 9
	}
	y = yoe + era*400
	if m <= 2 {
		y++
	}
	return y, m, d
}
