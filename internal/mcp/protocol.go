package mcp

import (
	"encoding/json"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	ProtocolVersionLatest = "2025-11-25"
	ProtocolVersionPrev   = "2025-06-18"

	ServerName     = "lak"
	DefaultVersion = "0.0.0"

	ServerInstructions = "Starts CLI agents (claude, codex, pi, agy) in terminal windows, types into them, and reports their lifecycle: idle, working, done, blocked, error, exited, closed. It keeps no records and never reads their output. To be woken on a change, run `lak agent wait <id> --since <since>` in the background; there is no wait tool. merge_request_inspect shows a GitLab MR or GitHub PR now; `lak mr watch` is CLI only, so run it in the background to be woken when it changes."

	// JSON-RPC 2.0 error codes.
	CodeParseError     = -32700
	CodeInvalidRequest = -32600
	CodeMethodNotFound = -32601
	CodeInvalidParams  = -32602
	CodeInternalError  = -32603
)

type jsonRPCRequest struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id,omitempty"`
	Method  string           `json:"method"`
	Params  json.RawMessage  `json:"params,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type jsonRPCResponse struct {
	JSONRPC string           `json:"jsonrpc"`
	ID      *json.RawMessage `json:"id"`
	Result  any              `json:"result,omitempty"`
	Error   *jsonRPCError    `json:"error,omitempty"`
}

type initializeParams struct {
	ProtocolVersion string `json:"protocolVersion"`
}

type serverCapabilities struct {
	Tools map[string]any `json:"tools"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion string             `json:"protocolVersion"`
	Capabilities    serverCapabilities `json:"capabilities"`
	ServerInfo      serverInfo         `json:"serverInfo"`
	Instructions    string             `json:"instructions"`
}

type toolDefinition struct {
	Name         string         `json:"name"`
	Description  string         `json:"description"`
	InputSchema  map[string]any `json:"inputSchema"`
	OutputSchema map[string]any `json:"outputSchema,omitempty"`
}

type listToolsResult struct {
	Tools []toolDefinition `json:"tools"`
}

type callToolParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type TextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type CallToolResult struct {
	IsError           bool          `json:"isError"`
	StructuredContent any           `json:"structuredContent"`
	Content           []TextContent `json:"content"`
}

func negotiateProtocolVersion(requested string) string {
	if requested == ProtocolVersionPrev {
		return ProtocolVersionPrev
	}
	return ProtocolVersionLatest
}

func marshalJSONNoEscape(v any) (string, error) {
	b, err := shared.MarshalJSONNoEscape(v)
	return string(b), err
}
