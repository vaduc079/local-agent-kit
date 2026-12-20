package shared

import (
	"errors"
	"testing"
)

func mustParseTimestamp(t *testing.T, s string) int64 {
	t.Helper()
	us, err := ParseTimestamp(s)
	if err != nil {
		t.Fatalf("ParseTimestamp(%q) unexpected error: %v", s, err)
	}
	return us
}

func TestTimeCodec(t *testing.T) {
	t.Run("round-trips 6-digit Z strings", func(t *testing.T) {
		for _, s := range []string{
			"2026-11-28T01:15:02.120000Z",
			"2026-11-28T01:29:58.310704Z",
			"1970-01-01T00:00:00.000000Z",
			"2024-02-29T23:59:59.999999Z",
			"2000-02-29T12:00:00.000000Z",
		} {
			got := FormatTimestamp(mustParseTimestamp(t, s))
			if got != s {
				t.Errorf("round-trip %q = %q", s, got)
			}
		}
	})

	t.Run("offsets and fractional precision", func(t *testing.T) {
		if got, want := mustParseTimestamp(t, "2026-11-28T08:15:02.120000+07:00"), mustParseTimestamp(t, "2026-11-28T01:15:02.120000Z"); got != want {
			t.Errorf("+07:00 mismatch: got %d, want %d", got, want)
		}
		if got, want := mustParseTimestamp(t, "2026-11-27T20:00:00-05:00"), mustParseTimestamp(t, "2026-11-28T01:00:00Z"); got != want {
			t.Errorf("-05:00 mismatch: got %d, want %d", got, want)
		}
		if got, want := mustParseTimestamp(t, "2026-11-28T01:00:00+00:00"), mustParseTimestamp(t, "2026-11-28T01:00:00-00:00"); got != want {
			t.Errorf("+00:00 vs -00:00 mismatch: got %d, want %d", got, want)
		}

		v := mustParseTimestamp(t, "2026-11-28T01:29:58.310704+07:00")
		if v%1_000_000 != 310704 {
			t.Errorf("fractional µs = %d, want 310704", v%1_000_000)
		}
		if got, want := FormatTimestamp(v), "2026-11-27T18:29:58.310704Z"; got != want {
			t.Errorf("FormatTimestamp = %q, want %q", got, want)
		}

		if diff := mustParseTimestamp(t, "2026-11-28T00:00:00.5Z") - mustParseTimestamp(t, "2026-11-28T00:00:00Z"); diff != 500_000 {
			t.Errorf("half second diff = %d, want 500000", diff)
		}
		if diff := mustParseTimestamp(t, "2026-11-28T00:00:00.000001Z") - mustParseTimestamp(t, "2026-11-28T00:00:00Z"); diff != 1 {
			t.Errorf("1µs diff = %d, want 1", diff)
		}
	})

	t.Run("exact epoch and MaxTimestampMicros bounds", func(t *testing.T) {
		if got := mustParseTimestamp(t, "1970-01-01T00:00:00Z"); got != MinTimestampMicros {
			t.Errorf("epoch = %d, want 0", got)
		}
		if got := mustParseTimestamp(t, "1970-01-01T07:00:00+07:00"); got != MinTimestampMicros {
			t.Errorf("epoch+07:00 = %d, want 0", got)
		}
		const maxStr = "2255-06-05T23:47:34.740991Z"
		if got := mustParseTimestamp(t, maxStr); got != MaxTimestampMicros {
			t.Errorf("max = %d, want %d", got, MaxTimestampMicros)
		}
		if got := FormatTimestamp(MaxTimestampMicros); got != maxStr {
			t.Errorf("FormatTimestamp(max) = %q, want %q", got, maxStr)
		}
	})

	t.Run("rejects malformed, invalid, and out-of-range inputs", func(t *testing.T) {
		cases := []struct {
			input   string
			wantMsg string
		}{
			{"", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"yesterday", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28 01:15:02Z", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28t01:15:02Z", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28T01:15:02z", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28T01:15:02", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28T01:15:02.Z", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28T01:15:02.1234567Z", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-11-28T01:15:02Z ", "expected ISO 8601 with up to 6 fractional digits and a UTC offset"},
			{"2026-13-28T01:15:02Z", "invalid date"},
			{"2026-00-28T01:15:02Z", "invalid date"},
			{"2026-02-30T01:15:02Z", "invalid date"},
			{"2026-02-29T01:15:02Z", "invalid date"},
			{"2100-02-29T01:15:02Z", "invalid date"},
			{"2026-11-28T24:00:00Z", "invalid time"},
			{"2026-11-28T01:60:00Z", "invalid time"},
			{"2026-11-28T01:15:60Z", "invalid time"},
			{"2026-11-28T01:15:02+25:00", "invalid UTC offset"},
			{"2026-11-28T01:15:02-24:00", "invalid UTC offset"},
			{"2026-11-28T01:15:02+01:60", "invalid UTC offset"},
			{"1969-12-31T23:59:59.999999Z", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"1970-01-01T00:00:00+00:01", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"0000-01-01T00:00:00Z", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"0000-01-01T00:00:00+23:59", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"0000-01-01T00:00:00-23:59", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"2255-06-05T23:47:34.740992Z", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"2256-01-01T00:00:00Z", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
			{"9999-12-31T23:59:59Z", "outside the supported range 1970-01-01 to 2255-06-05 UTC"},
		}
		for _, tc := range cases {
			_, err := ParseTimestamp(tc.input)
			if err == nil {
				t.Errorf("ParseTimestamp(%q) unexpectedly succeeded", tc.input)
				continue
			}
			var tpe *TimeParseError
			if !errors.As(err, &tpe) {
				t.Errorf("ParseTimestamp(%q) error type = %T, want *TimeParseError", tc.input, err)
				continue
			}
			if tpe.Message != tc.wantMsg {
				t.Errorf("ParseTimestamp(%q) message = %q, want %q", tc.input, tpe.Message, tc.wantMsg)
			}
		}
	})

	t.Run("IsCanonicalTimestamp", func(t *testing.T) {
		if !IsCanonicalTimestamp("2026-11-28T01:15:02.120000Z") {
			t.Error("expected canonical timestamp to pass")
		}
		for _, lenient := range []string{
			"2026-11-28T08:15:02.120000+07:00",
			"2026-11-28T01:15:02Z",
			"2026-11-28T01:15:02.12Z",
			"2026-11-28T01:15:02.120000+00:00",
			"2256-01-01T00:00:00.000000Z",
		} {
			if IsCanonicalTimestamp(lenient) {
				t.Errorf("IsCanonicalTimestamp(%q) = true, want false", lenient)
			}
		}
	})
}
