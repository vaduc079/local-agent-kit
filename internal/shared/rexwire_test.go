package shared

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestDecodeObservation(t *testing.T) {
	t.Run("snapshot with records and unknown fields", func(t *testing.T) {
		line := []byte(`{"type":"snapshot","records":[{"state":"working","updated_at":"2026-11-29T00:33:35.316289+07:00","app":"probe","effective_app":"probe","owner":{"pid":1},"msg":null}],"child":{"pid":1},"last_exit":null}`)
		obs, err := DecodeObservation(line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if obs.Type != ObsSnapshot || len(obs.Records) != 1 {
			t.Fatalf("unexpected obs: %+v", obs)
		}
		if obs.Records[0].App == nil || *obs.Records[0].App != "probe" {
			t.Errorf("app = %v, want probe", obs.Records[0].App)
		}
		if obs.Records[0].Msg != nil {
			t.Errorf("msg = %v, want nil", obs.Records[0].Msg)
		}
	})

	t.Run("record with non-string app ignores app without failing", func(t *testing.T) {
		line := []byte(`{"type":"status","id":"","record":{"state":"done","updated_at":"2026-11-28T01:00:00Z","app":3,"msg":false}}`)
		obs, err := DecodeObservation(line)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if obs.Record == nil || obs.Record.App != nil || obs.Record.Msg != nil {
			t.Errorf("unexpected record: %+v", obs.Record)
		}
	})

	t.Run("exited, closed, error observations", func(t *testing.T) {
		obs, err := DecodeObservation([]byte(`{"type":"exited","exit_code":7}`))
		if err != nil || obs.Type != ObsExited || obs.ExitCode == nil || *obs.ExitCode != 7 {
			t.Fatalf("exited decode failed: %+v, err=%v", obs, err)
		}
		obs, err = DecodeObservation([]byte(`{"type":"exited","exit_code":null}`))
		if err != nil || obs.Type != ObsExited || obs.ExitCode != nil {
			t.Fatalf("exited null decode failed: %+v, err=%v", obs, err)
		}
		obs, err = DecodeObservation([]byte(`{"type":"closed"}`))
		if err != nil || obs.Type != ObsClosed {
			t.Fatalf("closed decode failed: %+v, err=%v", obs, err)
		}
		obs, err = DecodeObservation([]byte(`{"type":"error","code":"boom","message":"failed"}`))
		if err != nil || obs.Type != ObsError || obs.Code != "boom" || obs.Message != "failed" {
			t.Fatalf("error decode failed: %+v, err=%v", obs, err)
		}
	})

	t.Run("rejects malformed lines", func(t *testing.T) {
		badLines := []string{
			``,
			`[]`,
			`{"type":"unknown"}`,
			`{"type":"snapshot","records":null,"child":null,"last_exit":null}`,
			`{"type":"snapshot","records":[{"state":"done","updated_at":"not-a-time"}],"child":null,"last_exit":null}`,
			`{"type":"snapshot","records":[],"child":null}`,
			`{"type":"status","id":"","record":null}`,
			`{"type":"status","id":"","record":{"state":"done","updated_at":"bad"}}`,
			`{"type":"exited","exit_code":1.5}`,
			`{"type":"exited","exit_code":1e2}`,
			`{"type":"exited","exit_code":+1}`,
			`{"type":"exited","exit_code":01}`,
			`{"type":"exited","exit_code":9223372036854775808}`,
			`{"type":"exited","exit_code":-9223372036854775809}`,
			`{"type":"exited","exit_code":"1"}`,
			`{"type":"exited"}`,
			`{"type":"error","code":"x"}`,
			`{"type":"closed"}{"extra":1}`,
		}
		for _, line := range badLines {
			if _, err := DecodeObservation([]byte(line)); err == nil {
				t.Errorf("DecodeObservation(%s) unexpectedly succeeded", line)
			}
		}
	})

	t.Run("accepts exact int64 boundary exit codes", func(t *testing.T) {
		for _, want := range []int{math.MinInt, 0, math.MaxInt} {
			line := []byte(`{"type":"exited","exit_code":` + strconv.Itoa(want) + `}`)
			obs, err := DecodeObservation(line)
			if err != nil || obs.ExitCode == nil || *obs.ExitCode != want {
				t.Fatalf("DecodeObservation(%s) = (%+v, %v), want %d", line, obs, err, want)
			}
		}
	})

	t.Run("decodes live Rex snapshot fixtures", func(t *testing.T) {
		for _, name := range []string{"read-state-records.json", "read-state-exited.json", "read-state-live.json"} {
			path := filepath.Join("..", "..", "test", "live", "fixtures", name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Skipf("fixture %s unavailable: %v", name, err)
				continue
			}
			var byBlock map[string]RexSnapshot
			if err := json.Unmarshal(data, &byBlock); err != nil {
				t.Errorf("unmarshal fixture %s failed: %v", name, err)
			}
			if len(byBlock) == 0 {
				t.Errorf("fixture %s decoded empty", name)
			}
		}
	})
}
