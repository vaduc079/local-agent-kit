package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func registeredTools() []toolDefinition {
	// Decision 4b: omit outputSchema from tools/list and keep descriptions concise
	// without redundant field docs or additionalProperties noise.
	return []toolDefinition{
		{
			Name:        "agent_new",
			Description: "Start a CLI agent with a first prompt in a new terminal window. Returns id and since; run `lak agent wait <id> --since <since>` in the background to wait.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"harness", "model", "prompt"},
				"properties": map[string]any{
					"harness": map[string]any{
						"type": "string",
						"enum": []string{"claude", "codex", "pi", "agy"},
					},
					"model": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
					"effort": map[string]any{
						"type":        "string",
						"minLength":   1,
						"description": "Reasoning effort level (model-dependent, e.g. low, medium, high, xhigh, max); defaults to the harness's default.",
					},
					"prompt": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
					"label": map[string]any{
						"type":        "string",
						"minLength":   1,
						"pattern":     "^[^-]",
						"description": "Window title; defaults to the harness name. Must not start with `-`.",
					},
					"cwd": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
				},
			},
		},
		{
			Name:        "agent_send",
			Description: "Type text into an agent's terminal and return since for the next wait. Only one party should type into an agent at a time; read its terminal first when answering a prompt.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id", "text"},
				"properties": map[string]any{
					"id": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
					"text": map[string]any{
						"type":        "string",
						"minLength":   1,
						"description": "Without submit, typed as is (\\r presses Enter, except text containing \\n is pasted so send \\r separately).",
					},
					"submit": map[string]any{
						"type":        "boolean",
						"default":     false,
						"description": "True: paste and press Enter as one message (refused when blocked or exited). False: type as is with no Enter or state check.",
					},
				},
			},
		},
		{
			Name:        "agent_inspect",
			Description: "Show one agent's current lifecycle state, timestamp, terminal location, app, and message.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
				},
			},
		},
		{
			Name:        "agent_close",
			Description: "Close an agent's terminal, which ends its CLI.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{
						"type":      "string",
						"minLength": 1,
					},
				},
			},
		},
		{
			Name:        "mr_inspect",
			Description: "Show a GitLab merge request's state, head, pipeline, approvals, unresolved threads, and merge verdict now. Returns since for `lak mr watch`.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"url"},
				"properties": map[string]any{
					"url": map[string]any{
						"type":        "string",
						"minLength":   1,
						"description": "https://gitlab.com/<group>/<project>/-/merge_requests/<iid>",
					},
				},
			},
		},
	}
}

// RenderAgentHints renders agent domain NextSteps for MCP responses.
func RenderAgentHints(steps []agentdomain.NextStep) []string {
	hints := make([]string, 0, len(steps)*2)
	for _, s := range steps {
		switch s.Kind {
		case agentdomain.StepSay:
			hints = append(hints, s.Text)
		case agentdomain.StepRun:
			hints = append(hints, s.Text, renderMCPCommand(s))
		}
	}
	return hints
}

func renderMCPCommand(s agentdomain.NextStep) string {
	switch s.Verb {
	case agentdomain.VerbWait:
		if s.Since == nil {
			return "lak agent wait " + s.ID
		}
		return "lak agent wait " + s.ID + " --since " + *s.Since
	case agentdomain.VerbSend:
		raw, _ := marshalJSONNoEscape(struct {
			ID   string `json:"id"`
			Text string `json:"text"`
		}{ID: s.ID, Text: "<text>"})
		return "agent_send " + raw
	case agentdomain.VerbSubmit:
		raw, _ := marshalJSONNoEscape(struct {
			ID     string `json:"id"`
			Text   string `json:"text"`
			Submit bool   `json:"submit"`
		}{ID: s.ID, Text: "<text>", Submit: true})
		return "agent_send " + raw
	case agentdomain.VerbClose:
		raw, _ := marshalJSONNoEscape(struct {
			ID string `json:"id"`
		}{ID: s.ID})
		return "agent_close " + raw
	case agentdomain.VerbInspect:
		raw, _ := marshalJSONNoEscape(struct {
			ID string `json:"id"`
		}{ID: s.ID})
		return "agent_inspect " + raw
	default:
		return ""
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (CallToolResult, *jsonRPCError) {
	switch name {
	case "agent_new":
		return s.callAgentNew(ctx, rawArgs), nil
	case "agent_send":
		return s.callAgentSend(ctx, rawArgs), nil
	case "agent_inspect":
		return s.callAgentInspect(ctx, rawArgs), nil
	case "agent_close":
		return s.callAgentClose(ctx, rawArgs), nil
	case "mr_inspect":
		return s.callMRInspect(ctx, rawArgs), nil
	default:
		return CallToolResult{}, &jsonRPCError{
			Code:    CodeInvalidParams,
			Message: fmt.Sprintf("unknown tool: %s", name),
		}
	}
}

func (s *Server) callAgentNew(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	callerID, err := agent.DetectRuntime(s.env)
	if err != nil {
		return agentErrorResult(err)
	}
	obj, err := decodeArgsObject(rawArgs)
	if err != nil {
		return invalidArgResult(err.Error())
	}

	harness, err := requireStringField(obj, "harness")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	model, err := requireStringField(obj, "model")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	prompt, err := requireStringField(obj, "prompt")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	effort, err := optionalStringField(obj, "effort")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	label, err := optionalStringField(obj, "label")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	cwd, err := optionalStringField(obj, "cwd")
	if err != nil {
		return invalidArgResult(err.Error())
	}

	// MCP forwards cwd verbatim (no filepath.Abs); Service.New defaults omitted cwd to os.Getwd.
	res, err := s.agents.New(ctx, callerID, agentdomain.NewInput{
		Harness: agentdomain.Harness(harness),
		Model:   model,
		Effort:  effort,
		Prompt:  prompt,
		Label:   label,
		Cwd:     cwd,
	})
	if err != nil {
		return agentErrorResult(err)
	}
	return okResult(res.ToOutput(RenderAgentHints))
}

func (s *Server) callAgentSend(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if _, err := agent.DetectRuntime(s.env); err != nil {
		return agentErrorResult(err)
	}
	obj, err := decodeArgsObject(rawArgs)
	if err != nil {
		return invalidArgResult(err.Error())
	}

	id, err := requireStringField(obj, "id")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	text, err := requireStringField(obj, "text")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	submit, err := optionalBoolField(obj, "submit", false)
	if err != nil {
		return invalidArgResult(err.Error())
	}

	res, err := s.agents.Send(ctx, agentdomain.SendInput{
		ID:     id,
		Text:   text,
		Submit: submit,
	})
	if err != nil {
		return agentErrorResult(err)
	}
	return okResult(res.ToOutput(RenderAgentHints))
}

func (s *Server) callAgentInspect(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if _, err := agent.DetectRuntime(s.env); err != nil {
		return agentErrorResult(err)
	}
	obj, err := decodeArgsObject(rawArgs)
	if err != nil {
		return invalidArgResult(err.Error())
	}

	id, err := requireStringField(obj, "id")
	if err != nil {
		return invalidArgResult(err.Error())
	}

	res, err := s.agents.Inspect(ctx, agentdomain.InspectInput{ID: id})
	if err != nil {
		return agentErrorResult(err)
	}
	return okResult(res.ToOutput(RenderAgentHints))
}

func (s *Server) callAgentClose(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	if _, err := agent.DetectRuntime(s.env); err != nil {
		return agentErrorResult(err)
	}
	obj, err := decodeArgsObject(rawArgs)
	if err != nil {
		return invalidArgResult(err.Error())
	}

	id, err := requireStringField(obj, "id")
	if err != nil {
		return invalidArgResult(err.Error())
	}

	res, err := s.agents.Close(ctx, agentdomain.CloseInput{ID: id})
	if err != nil {
		return agentErrorResult(err)
	}
	return okResult(res.ToOutput(RenderAgentHints))
}

func (s *Server) callMRInspect(ctx context.Context, rawArgs json.RawMessage) CallToolResult {
	// mr_inspect does NOT require REX_BLOCK.
	obj, err := decodeArgsObject(rawArgs)
	if err != nil {
		return invalidArgResult(err.Error())
	}
	rawURL, err := requireStringField(obj, "url")
	if err != nil {
		return invalidArgResult(err.Error())
	}
	ref, err := mrdomain.ParseMrRef(rawURL)
	if err != nil {
		return mrErrorResult(err)
	}
	out, err := s.mrs.Inspect(ctx, ref)
	if err != nil {
		return mrErrorResult(err)
	}
	return okResult(out)
}

func okResult(payload any) CallToolResult {
	text, _ := marshalJSONNoEscape(payload)
	return CallToolResult{
		IsError:           false,
		StructuredContent: payload,
		Content:           []TextContent{{Type: "text", Text: text}},
	}
}

func errorResult(payload shared.ErrorPayload) CallToolResult {
	text, _ := marshalJSONNoEscape(payload)
	return CallToolResult{
		IsError:           true,
		StructuredContent: payload,
		Content:           []TextContent{{Type: "text", Text: text}},
	}
}

func invalidArgResult(msg string) CallToolResult {
	return errorResult(shared.NewErrorPayload("INVALID_ARGUMENT", msg, nil))
}

func agentErrorResult(err error) CallToolResult {
	var ae *agentdomain.AgentError
	if errors.As(err, &ae) {
		return errorResult(shared.NewErrorPayload(string(ae.Code), ae.Message, RenderAgentHints(ae.Steps)))
	}
	return errorResult(shared.NewErrorPayload(string(agentdomain.ErrRuntimeError), err.Error(), nil))
}

func mrErrorResult(err error) CallToolResult {
	var me *mrdomain.MrError
	if errors.As(err, &me) {
		return errorResult(shared.NewErrorPayload(string(me.Code), me.Message, nil))
	}
	return errorResult(shared.NewErrorPayload(string(mrdomain.ErrForgeError), err.Error(), nil))
}

func decodeArgsObject(raw json.RawMessage) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return map[string]json.RawMessage{}, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil || obj == nil {
		return nil, errors.New("arguments must be a JSON object")
	}
	return obj, nil
}

func requireStringField(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok {
		return "", fmt.Errorf("missing required field %q", key)
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", fmt.Errorf("field %q must be a string", key)
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return "", fmt.Errorf("field %q must be a string", key)
	}
	return v, nil
}

func optionalStringField(obj map[string]json.RawMessage, key string) (*string, error) {
	raw, ok := obj[key]
	if !ok {
		return nil, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, fmt.Errorf("field %q must be a string", key)
	}
	var v string
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, fmt.Errorf("field %q must be a string", key)
	}
	return &v, nil
}

func optionalBoolField(obj map[string]json.RawMessage, key string, def bool) (bool, error) {
	raw, ok := obj[key]
	if !ok {
		return def, nil
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false, fmt.Errorf("field %q must be a boolean", key)
	}
	var v bool
	if err := json.Unmarshal(raw, &v); err != nil {
		return false, fmt.Errorf("field %q must be a boolean", key)
	}
	return v, nil
}
