package shared

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
)

// RexRecord preserves optional fields from Rex OSC 7501 status reports.
type RexRecord struct {
	ID        string  `json:"id,omitempty"`
	State     string  `json:"state"`
	Kind      *string `json:"kind,omitempty"`
	UpdatedAt string  `json:"updated_at"`
	App       *string `json:"app,omitempty"`
	Msg       *string `json:"msg,omitempty"`
}

func (r *RexRecord) UnmarshalJSON(data []byte) error {
	raw, err := decodeObject(data)
	if err != nil {
		return err
	}

	var out RexRecord
	stateRaw, ok := raw["state"]
	if !ok {
		return errors.New("record missing state")
	}
	if err := decodeStrictString(stateRaw, &out.State); err != nil {
		return fmt.Errorf("record state: %w", err)
	}

	updatedRaw, ok := raw["updated_at"]
	if !ok {
		return errors.New("record missing updated_at")
	}
	if err := decodeStrictString(updatedRaw, &out.UpdatedAt); err != nil {
		return fmt.Errorf("record updated_at: %w", err)
	}
	if _, err := ParseTimestamp(out.UpdatedAt); err != nil {
		return fmt.Errorf("record updated_at: %w", err)
	}

	if idRaw, ok := raw["id"]; ok {
		if err := decodeStrictString(idRaw, &out.ID); err != nil {
			return fmt.Errorf("record id: %w", err)
		}
	}

	if kindRaw, ok := raw["kind"]; ok && !isJSONNull(kindRaw) {
		var s string
		if err := decodeStrictString(kindRaw, &s); err != nil {
			return fmt.Errorf("record kind: %w", err)
		}
		out.Kind = &s
	}

	// app and msg are part of Rex's open record rest: extract only when JSON strings,
	// silently ignoring null or non-string values (matching StructWithRest).
	if appRaw, ok := raw["app"]; ok {
		var s string
		if decodeStrictString(appRaw, &s) == nil {
			out.App = &s
		}
	}
	if msgRaw, ok := raw["msg"]; ok {
		var s string
		if decodeStrictString(msgRaw, &s) == nil {
			out.Msg = &s
		}
	}

	*r = out
	return nil
}

type RexLastExit struct {
	ExitCode *int `json:"exit_code,omitempty"`
}

func (e *RexLastExit) UnmarshalJSON(data []byte) error {
	raw, err := decodeObject(data)
	if err != nil {
		return err
	}
	var out RexLastExit
	if codeRaw, ok := raw["exit_code"]; ok && !isJSONNull(codeRaw) {
		v, err := decodeStrictInt(codeRaw)
		if err != nil {
			return fmt.Errorf("last_exit.exit_code: %w", err)
		}
		out.ExitCode = &v
	}
	*e = out
	return nil
}

type RexSnapshot struct {
	Records  []RexRecord    `json:"records"`
	Child    map[string]any `json:"child"`
	LastExit *RexLastExit   `json:"last_exit"`
}

type RexRead struct {
	Gone     bool
	Snapshot RexSnapshot
}

// ObservationType discriminates wait-agent.lua NDJSON lines.
type ObservationType string

const (
	ObsSnapshot ObservationType = "snapshot"
	ObsStatus   ObservationType = "status"
	ObsExited   ObservationType = "exited"
	ObsClosed   ObservationType = "closed"
	ObsError    ObservationType = "error"
)

type Observation struct {
	Type ObservationType `json:"type"`
	// snapshot fields:
	Records  []RexRecord    `json:"records,omitempty"`
	Child    map[string]any `json:"child,omitempty"`
	LastExit *RexLastExit   `json:"last_exit,omitempty"`
	// status fields:
	ID     string     `json:"id,omitempty"`
	Record *RexRecord `json:"record,omitempty"`
	// exited fields:
	ExitCode *int `json:"exit_code,omitempty"`
	// error fields:
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// DecodeObservation strictly decodes and validates one wait-agent.lua NDJSON line
// (validating updated_at timestamps on snapshot/status records).
func DecodeObservation(line []byte) (Observation, error) {
	raw, err := decodeObject(line)
	if err != nil {
		return Observation{}, err
	}

	typeRaw, ok := raw["type"]
	if !ok {
		return Observation{}, errors.New("observation missing type")
	}
	var typ string
	if err := decodeStrictString(typeRaw, &typ); err != nil {
		return Observation{}, fmt.Errorf("observation type: %w", err)
	}

	switch ObservationType(typ) {
	case ObsSnapshot:
		recordsRaw, ok := raw["records"]
		if !ok || isJSONNull(recordsRaw) {
			return Observation{}, errors.New("snapshot missing records array")
		}
		var records []RexRecord
		if err := json.Unmarshal(recordsRaw, &records); err != nil {
			return Observation{}, fmt.Errorf("snapshot records: %w", err)
		}
		if records == nil {
			records = []RexRecord{}
		}

		childRaw, ok := raw["child"]
		if !ok {
			return Observation{}, errors.New("snapshot missing child")
		}
		var child map[string]any
		if !isJSONNull(childRaw) {
			if _, err := decodeObject(childRaw); err != nil {
				return Observation{}, fmt.Errorf("snapshot child: %w", err)
			}
			if err := json.Unmarshal(childRaw, &child); err != nil {
				return Observation{}, fmt.Errorf("snapshot child: %w", err)
			}
		}

		lastExitRaw, ok := raw["last_exit"]
		if !ok {
			return Observation{}, errors.New("snapshot missing last_exit")
		}
		var lastExit *RexLastExit
		if !isJSONNull(lastExitRaw) {
			var le RexLastExit
			if err := json.Unmarshal(lastExitRaw, &le); err != nil {
				return Observation{}, fmt.Errorf("snapshot last_exit: %w", err)
			}
			lastExit = &le
		}

		return Observation{
			Type:     ObsSnapshot,
			Records:  records,
			Child:    child,
			LastExit: lastExit,
		}, nil

	case ObsStatus:
		idRaw, ok := raw["id"]
		if !ok {
			return Observation{}, errors.New("status missing id")
		}
		var id string
		if err := decodeStrictString(idRaw, &id); err != nil {
			return Observation{}, fmt.Errorf("status id: %w", err)
		}

		recRaw, ok := raw["record"]
		if !ok || isJSONNull(recRaw) {
			return Observation{}, errors.New("status missing record")
		}
		var rec RexRecord
		if err := json.Unmarshal(recRaw, &rec); err != nil {
			return Observation{}, fmt.Errorf("status record: %w", err)
		}

		return Observation{
			Type:   ObsStatus,
			ID:     id,
			Record: &rec,
		}, nil

	case ObsExited:
		codeRaw, ok := raw["exit_code"]
		if !ok {
			return Observation{}, errors.New("exited missing exit_code")
		}
		var exitCode *int
		if !isJSONNull(codeRaw) {
			v, err := decodeStrictInt(codeRaw)
			if err != nil {
				return Observation{}, fmt.Errorf("exited exit_code: %w", err)
			}
			exitCode = &v
		}
		return Observation{
			Type:     ObsExited,
			ExitCode: exitCode,
		}, nil

	case ObsClosed:
		return Observation{Type: ObsClosed}, nil

	case ObsError:
		codeRaw, ok := raw["code"]
		if !ok {
			return Observation{}, errors.New("error observation missing code")
		}
		var code string
		if err := decodeStrictString(codeRaw, &code); err != nil {
			return Observation{}, fmt.Errorf("error observation code: %w", err)
		}
		msgRaw, ok := raw["message"]
		if !ok {
			return Observation{}, errors.New("error observation missing message")
		}
		var msg string
		if err := decodeStrictString(msgRaw, &msg); err != nil {
			return Observation{}, fmt.Errorf("error observation message: %w", err)
		}
		return Observation{
			Type:    ObsError,
			Code:    code,
			Message: msg,
		}, nil

	default:
		return Observation{}, fmt.Errorf("unknown observation type %q", typ)
	}
}

func decodeObject(data []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var m map[string]json.RawMessage
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON data")
	}
	if m == nil {
		return nil, errors.New("expected JSON object")
	}
	return m, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeStrictString(raw json.RawMessage, dst *string) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return errors.New("expected string")
	}
	return json.Unmarshal(trimmed, dst)
}

func decodeStrictInt(raw json.RawMessage) (int, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] == '+' || !json.Valid(trimmed) {
		return 0, errors.New("expected integer")
	}
	n, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, errors.New("integer out of range")
		}
		return 0, errors.New("expected integer")
	}
	if n < math.MinInt || n > math.MaxInt {
		return 0, errors.New("integer out of range")
	}
	return int(n), nil
}
