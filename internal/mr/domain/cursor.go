package domain

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	cursorPrefix     = "v2."
	invalidCursorMsg = "Expected a cursor from lak mr"
)

type BaselineCI struct {
	Key        string      `json:"key"`
	Status     FinalStatus `json:"status"`
	FinishedAt *string     `json:"finished_at"` // lenient Timestamp | null
}

type NotesThrough struct {
	At  string   `json:"at"`  // lenient Timestamp
	IDs []string `json:"ids"` // never nil
}

type Baseline struct {
	Head               string        `json:"head"`
	CI                 *BaselineCI   `json:"ci"`
	Verdict            Verdict       `json:"verdict"`
	Draft              bool          `json:"draft"`
	ChangesRequestedBy []string      `json:"changes_requested_by"` // never nil
	NotesThrough       *NotesThrough `json:"notes_through"`
}

// EncodeCursor returns "v2." + base64.RawURLEncoding(JSON(b)).
func EncodeCursor(b Baseline) (string, error) {
	wire := b
	wire.ChangesRequestedBy = sortedUnique(wire.ChangesRequestedBy)
	if wire.NotesThrough != nil && wire.NotesThrough.IDs == nil {
		nt := *wire.NotesThrough
		nt.IDs = []string{}
		wire.NotesThrough = &nt
	}
	raw, err := shared.MarshalJSONNoEscape(wire)
	if err != nil {
		return "", err
	}
	return cursorPrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// DecodeCursor validates ^v2\.[A-Za-z0-9_-]+$, decodes base64url + JSON, and strictly verifies
// all 6 required keys and their exact types (rejecting v1 cursors, non-final CI status,
// invalid timestamps, and wrong types).
func DecodeCursor(cursor string) (Baseline, error) {
	payload, ok := strings.CutPrefix(cursor, cursorPrefix)
	if !ok || !isRawBase64URL(payload) {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	obj, err := decodeJSONObject(raw)
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}

	head, err := decodeRequiredString(obj, "head")
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	ci, err := decodeBaselineCI(obj)
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	verdictStr, err := decodeRequiredString(obj, "verdict")
	if err != nil || !IsValidVerdict(Verdict(verdictStr)) {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	draft, err := decodeRequiredBool(obj, "draft")
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	changesReq, err := decodeRequiredStringSlice(obj, "changes_requested_by")
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}
	notesThrough, err := decodeNotesThrough(obj)
	if err != nil {
		return Baseline{}, NewError(ErrInvalidArgument, invalidCursorMsg)
	}

	return Baseline{
		Head:               head,
		CI:                 ci,
		Verdict:            Verdict(verdictStr),
		Draft:              draft,
		ChangesRequestedBy: sortedUnique(changesReq),
		NotesThrough:       notesThrough,
	}, nil
}

func isRawBase64URL(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		valid := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '-'
		if !valid {
			return false
		}
	}
	return true
}

func decodeJSONObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, io.ErrUnexpectedEOF
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, io.ErrUnexpectedEOF
	}
	if obj == nil {
		return nil, io.ErrUnexpectedEOF
	}
	return obj, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func decodeRequiredString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", io.ErrUnexpectedEOF
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return "", io.ErrUnexpectedEOF
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", err
	}
	return s, nil
}

func decodeRequiredBool(obj map[string]json.RawMessage, key string) (bool, error) {
	raw, ok := obj[key]
	if !ok {
		return false, io.ErrUnexpectedEOF
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, nil
	}
	return false, io.ErrUnexpectedEOF
}

func decodeRequiredStringSlice(obj map[string]json.RawMessage, key string) ([]string, error) {
	raw, ok := obj[key]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, io.ErrUnexpectedEOF
	}
	var elemRaws []json.RawMessage
	if err := json.Unmarshal(trimmed, &elemRaws); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(elemRaws))
	for _, elem := range elemRaws {
		t := bytes.TrimSpace(elem)
		if len(t) == 0 || t[0] != '"' {
			return nil, io.ErrUnexpectedEOF
		}
		var s string
		if err := json.Unmarshal(t, &s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func decodeBaselineCI(obj map[string]json.RawMessage) (*BaselineCI, error) {
	raw, ok := obj["ci"]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	if isJSONNull(raw) {
		return nil, nil
	}
	sub, err := decodeJSONObject(raw)
	if err != nil {
		return nil, err
	}
	key, err := decodeRequiredString(sub, "key")
	if err != nil {
		return nil, err
	}
	statusStr, err := decodeRequiredString(sub, "status")
	if err != nil || !IsFinalStatus(statusStr) {
		return nil, io.ErrUnexpectedEOF
	}
	finRaw, ok := sub["finished_at"]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	var finishedAt *string
	if !isJSONNull(finRaw) {
		s, err := decodeRequiredString(sub, "finished_at")
		if err != nil {
			return nil, err
		}
		if _, err := shared.ParseTimestamp(s); err != nil {
			return nil, err
		}
		finishedAt = &s
	}
	return &BaselineCI{
		Key:        key,
		Status:     FinalStatus(statusStr),
		FinishedAt: finishedAt,
	}, nil
}

func decodeNotesThrough(obj map[string]json.RawMessage) (*NotesThrough, error) {
	raw, ok := obj["notes_through"]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	if isJSONNull(raw) {
		return nil, nil
	}
	sub, err := decodeJSONObject(raw)
	if err != nil {
		return nil, err
	}
	at, err := decodeRequiredString(sub, "at")
	if err != nil {
		return nil, err
	}
	if _, err := shared.ParseTimestamp(at); err != nil {
		return nil, err
	}
	ids, err := decodeRequiredStringSlice(sub, "ids")
	if err != nil {
		return nil, err
	}
	return &NotesThrough{At: at, IDs: ids}, nil
}
