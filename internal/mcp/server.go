package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/mr"
)

const maxLineBytes = 4 * 1024 * 1024 // 4 MiB

type ServerConfig struct {
	Version string
	Env     func(string) string
	Agents  *agent.Service
	MRs     *mr.Service
}

type Server struct {
	version string
	env     func(string) string
	agents  *agent.Service
	mrs     *mr.Service
}

func NewServer(cfg ServerConfig) *Server {
	version := cfg.Version
	if version == "" {
		version = DefaultVersion
	}
	env := cfg.Env
	if env == nil {
		env = os.Getenv
	}
	return &Server{
		version: version,
		env:     env,
		agents:  cfg.Agents,
		mrs:     cfg.MRs,
	}
}

type scanMsg struct {
	line []byte
	err  error
}

// Serve runs the newline-delimited JSON-RPC 2.0 loop until EOF or context cancellation.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), maxLineBytes)

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	done := make(chan struct{})
	defer close(done)

	lines := make(chan scanMsg)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 {
				continue
			}
			cp := append([]byte(nil), line...)
			select {
			case lines <- scanMsg{line: cp}:
			case <-done:
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case lines <- scanMsg{err: err}:
			case <-done:
			}
		}
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-lines:
			if !ok {
				return nil
			}
			if msg.err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return msg.err
			}
			resp := s.handleLine(ctx, msg.line)
			if resp == nil {
				continue
			}
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
}

func (s *Server) handleLine(ctx context.Context, line []byte) *jsonRPCResponse {
	var req jsonRPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		return errorResponse(nil, CodeParseError, "parse error: "+err.Error())
	}
	if req.JSONRPC != "2.0" || req.Method == "" {
		return errorResponse(req.ID, CodeInvalidRequest, "invalid JSON-RPC 2.0 request")
	}

	isNotification := req.ID == nil
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}

	var result any
	var rpcErr *jsonRPCError

	switch req.Method {
	case "initialize":
		var params initializeParams
		if len(bytes.TrimSpace(req.Params)) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				rpcErr = &jsonRPCError{Code: CodeInvalidParams, Message: "invalid initialize params: " + err.Error()}
				break
			}
		}
		result = initializeResult{
			ProtocolVersion: negotiateProtocolVersion(params.ProtocolVersion),
			Capabilities:    serverCapabilities{Tools: map[string]any{}},
			ServerInfo:      serverInfo{Name: ServerName, Version: s.version},
			Instructions:    ServerInstructions,
		}
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = listToolsResult{Tools: registeredTools()}
	case "tools/call":
		var params callToolParams
		if len(bytes.TrimSpace(req.Params)) == 0 {
			rpcErr = &jsonRPCError{Code: CodeInvalidParams, Message: "missing tools/call params"}
			break
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || params.Name == "" {
			rpcErr = &jsonRPCError{Code: CodeInvalidParams, Message: "invalid tools/call params"}
			break
		}
		var callRes CallToolResult
		callRes, rpcErr = s.callTool(ctx, params.Name, params.Arguments)
		if rpcErr == nil {
			result = callRes
		}
	default:
		rpcErr = &jsonRPCError{Code: CodeMethodNotFound, Message: "method not found: " + req.Method}
	}

	if isNotification {
		return nil
	}
	if rpcErr != nil {
		return errorResponse(req.ID, rpcErr.Code, rpcErr.Message)
	}
	return &jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  result,
	}
}

func errorResponse(id *json.RawMessage, code int, msg string) *jsonRPCResponse {
	if id == nil {
		nullID := json.RawMessage("null")
		id = &nullID
	}
	return &jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonRPCError{Code: code, Message: msg},
	}
}
