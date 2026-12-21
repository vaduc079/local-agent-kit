package shared

import (
	"testing"
	"time"
)

func TestParseDurationArg(t *testing.T) {
	valid := []struct {
		in   string
		want time.Duration
	}{
		{"1ms", time.Millisecond},
		{"500ms", 500 * time.Millisecond},
		{"10s", 10 * time.Second},
		{"90s", 90 * time.Second},
		{"30m", 30 * time.Minute},
		{"2h", 2 * time.Hour},
		{"1d", 24 * time.Hour},
		{"106751d", 106751 * 24 * time.Hour},
		{"9999999999ms", 9999999999 * time.Millisecond},
	}
	for _, tc := range valid {
		got, err := ParseDurationArg(tc.in)
		if err != nil {
			t.Errorf("ParseDurationArg(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseDurationArg(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"2",
		"h",
		"-1h",
		"+1h",
		"0h",
		"0s",
		"0ms",
		"01s",
		"1.5h",
		"2 hours",
		"2H",
		"2S",
		"2m ",
		"99999999999h",
		"10000000000ms",
		// Overflow cases for int64 time.Duration:
		"9999999999d",
		"106752d",
		"9999999999h",
		"9999999999m",
		"9999999999s",
	}
	for _, in := range invalid {
		if got, err := ParseDurationArg(in); err == nil {
			t.Errorf("ParseDurationArg(%q) = %v, want error", in, got)
		}
	}
}

func TestFormatDurationArg(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{24 * time.Hour, "1d"},
		{2 * time.Hour, "2h"},
		{90 * time.Minute, "90m"},
		{60 * time.Second, "1m"},
		{90 * time.Second, "90s"},
		{1500 * time.Millisecond, "1500ms"},
		{time.Millisecond, "1ms"},
	}
	for _, tc := range cases {
		if got := FormatDurationArg(tc.d); got != tc.want {
			t.Errorf("FormatDurationArg(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}
