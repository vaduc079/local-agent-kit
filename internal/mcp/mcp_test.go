package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/mr"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type fakeHarness struct {
	name agentdomain.Harness
}

func (h fakeHarness) Name() agentdomain.Harness { return h.name }
func (h fakeHarness) BuildArgv(spec agent.HarnessSpec) []string {
	return []string{string(h.name), "--model", spec.Model, "--", spec.Prompt}
}

type fakeRuntime struct {
	launchSpec agent.LaunchSpec
	launchInfo agentdomain.RuntimeInfo
	launchErr  error

	readResult agent.ReadResult
	readErr    error

	typedID    string
	typedText  string
	typeErr    error
	submitID   string
	submitText string
	submitErr  error

	closeGone bool
	closeErr  error
}

func (r *fakeRuntime) Launch(_ context.Context, spec agent.LaunchSpec) (agentdomain.RuntimeInfo, error) {
	r.launchSpec = spec
	return r.launchInfo, r.launchErr
}
func (r *fakeRuntime) Read(_ context.Context, _ string) (agent.ReadResult, error) {
	return r.readResult, r.readErr
}
func (r *fakeRuntime) TypeText(_ context.Context, id, text string) error {
	r.typedID, r.typedText = id, text
	return r.typeErr
}
func (r *fakeRuntime) SubmitText(_ context.Context, id, text string) error {
	r.submitID, r.submitText = id, text
	return r.submitErr
}
func (r *fakeRuntime) Close(_ context.Context, _ string) (bool, error) {
	return r.closeGone, r.closeErr
}
func (r *fakeRuntime) Watch(_ context.Context, _ string) (agent.WatchStream, error) {
	return nil, agentdomain.NewError(agentdomain.ErrRuntimeError, "not implemented")
}

type fakeForge struct {
	snap *mrdomain.MrSnapshot
	err  error
}

func (f *fakeForge) Read(_ context.Context, _ mrdomain.MrRef, _ mr.ReadOptions) (*mrdomain.MrSnapshot, error) {
	return f.snap, f.err
}

func newTestServer(env map[string]string, rt *fakeRuntime, fg *fakeForge) *Server {
	clk := shared.NewFakeClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	agents := agent.NewService(rt, []agent.Harness{
		fakeHarness{name: agentdomain.HarnessClaude},
		fakeHarness{name: agentdomain.HarnessCodex},
		fakeHarness{name: agentdomain.HarnessPi},
		fakeHarness{name: agentdomain.HarnessAgy},
	}, clk, func() (string, error) { return "/default/cwd", nil })
	mrs := mr.NewService(fg, clk)
	return NewServer(ServerConfig{
		Version: "0.0.0",
		Env:     func(k string) string { return env[k] },
		Agents:  agents,
		MRs:     mrs,
	})
}

func runSession(t *testing.T, srv *Server, requests ...string) []map[string]any {
	t.Helper()
	pr, pw := io.Pipe()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(context.Background(), pr, &out)
	}()

	for _, req := range requests {
		if _, err := io.WriteString(pw, req+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
	}
	_ = pw.Close()

	if err := <-done; err != nil {
		t.Fatalf("Serve error: %v", err)
	}

	var resps []map[string]any
	sc := bufio.NewScanner(&out)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err != nil {
			t.Fatalf("unmarshal response %q: %v", line, err)
		}
		resps = append(resps, obj)
	}
	return resps
}

func TestInitializeNegotiationPingAndNotifications(t *testing.T) {
	srv := newTestServer(nil, &fakeRuntime{}, &fakeForge{})
	resps := runSession(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
	)

	if len(resps) != 3 {
		t.Fatalf("len(resps) = %d, want 3 (notification must produce no response)", len(resps))
	}

	r1 := resps[0]["result"].(map[string]any)
	if r1["protocolVersion"] != ProtocolVersionLatest {
		t.Fatalf("negotiated version = %v, want %s", r1["protocolVersion"], ProtocolVersionLatest)
	}
	info := r1["serverInfo"].(map[string]any)
	if info["name"] != "lak" || info["version"] != "0.0.0" {
		t.Fatalf("serverInfo = %v", info)
	}
	if r1["instructions"] != ServerInstructions {
		t.Fatalf("instructions mismatch:\ngot:  %q\nwant: %q", r1["instructions"], ServerInstructions)
	}

	r2 := resps[1]["result"].(map[string]any)
	if r2["protocolVersion"] != ProtocolVersionPrev {
		t.Fatalf("negotiated version = %v, want %s", r2["protocolVersion"], ProtocolVersionPrev)
	}

	r3 := resps[2]["result"].(map[string]any)
	if len(r3) != 0 {
		t.Fatalf("ping result = %v, want {}", r3)
	}
}

func TestToolsListSchemasAndByteBudget(t *testing.T) {
	srv := newTestServer(nil, &fakeRuntime{}, &fakeForge{})
	var out bytes.Buffer
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n")
	if err := srv.Serve(context.Background(), in, &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	raw := strings.TrimSpace(out.String())
	t.Logf("tools/list response size: %d bytes", len(raw))
	if len(raw) > 6144 {
		t.Fatalf("tools/list size = %d bytes, exceeds 6144 B budget", len(raw))
	}
	if strings.Contains(raw, `\u003c`) || strings.Contains(raw, `\u003e`) {
		t.Fatalf("tools/list must not HTML-escape angle brackets: %s", raw)
	}

	var resp struct {
		Result struct {
			Tools []map[string]any `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	wantOrder := []string{"agent_new", "agent_send", "agent_inspect", "agent_close", "merge_request_inspect"}
	wantRequired := map[string][]string{
		"agent_new":     {"id", "runtime", "since", "hints"},
		"agent_send":    {"id", "since", "hints"},
		"agent_inspect": {"id", "runtime", "state", "state_at", "hints"},
		"agent_close":   {"id", "hints"},
		"merge_request_inspect": {
			"forge", "url", "state", "draft", "head", "merge", "ci",
			"reviews", "unresolved_threads", "since", "hints",
		},
	}
	if len(resp.Result.Tools) != len(wantOrder) {
		t.Fatalf("tool count = %d, want %d", len(resp.Result.Tools), len(wantOrder))
	}
	for i, want := range wantOrder {
		tool := resp.Result.Tools[i]
		if tool["name"] != want {
			t.Fatalf("tool[%d] = %v, want %s", i, tool["name"], want)
		}
		outSchema, ok := tool["outputSchema"].(map[string]any)
		if !ok || outSchema == nil {
			t.Fatalf("tool %s missing outputSchema", want)
		}
		if outSchema["type"] != "object" {
			t.Fatalf("tool %s outputSchema.type = %v, want object", want, outSchema["type"])
		}
		props, ok := outSchema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("tool %s outputSchema missing properties", want)
		}
		reqRaw, ok := outSchema["required"].([]any)
		if !ok {
			t.Fatalf("tool %s outputSchema missing required", want)
		}
		gotReq := make([]string, len(reqRaw))
		for j, r := range reqRaw {
			gotReq[j] = r.(string)
			if _, hasProp := props[gotReq[j]]; !hasProp {
				t.Fatalf("tool %s outputSchema required field %q missing from properties", want, gotReq[j])
			}
		}
		if strings.Join(gotReq, ",") != strings.Join(wantRequired[want], ",") {
			t.Fatalf("tool %s outputSchema.required = %v, want %v", want, gotReq, wantRequired[want])
		}
	}

	// Verify agent_send keeps the focus warning and "type \r separately" wording.
	sendTool := resp.Result.Tools[1]
	sendDesc := sendTool["description"].(string)
	if !strings.Contains(sendDesc, "whatever has focus") {
		t.Fatalf("agent_send description missing focus warning: %q", sendDesc)
	}
	textProp := sendTool["inputSchema"].(map[string]any)["properties"].(map[string]any)["text"].(map[string]any)
	if !strings.Contains(textProp["description"].(string), `type \r separately`) {
		t.Fatalf("agent_send text description = %q, want 'type \\r separately'", textProp["description"])
	}
}

func TestDetectRuntimeBeforeArgDecodeAndMRWithoutRexBlock(t *testing.T) {
	fg := &fakeForge{
		snap: &mrdomain.MrSnapshot{
			Username:            "alice",
			State:               mrdomain.StateOpen,
			Head:                "abc123",
			DetailedMergeStatus: "mergeable",
			ProjectHasCI:        false,
			Reviews:             mrdomain.Reviews{Approved: true, ApprovedBy: []string{"bob"}, ChangesRequestedBy: []string{}},
		},
	}
	// REX_BLOCK is NOT set.
	srv := newTestServer(map[string]string{}, &fakeRuntime{}, fg)

	resps := runSession(t, srv,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_new","arguments":{"harness":123}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agent_send","arguments":{"id":42}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agent_inspect","arguments":{"id":42}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"agent_close","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"merge_request_inspect","arguments":{"url":"https://gitlab.com/g/p/-/merge_requests/7"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"merge_request_inspect","arguments":{"url":"https://github.com/octocat/hello-world/pull/7"}}}`,
	)

	if len(resps) != 6 {
		t.Fatalf("len(resps) = %d, want 6", len(resps))
	}
	for i := range 4 {
		res := resps[i]["result"].(map[string]any)
		if res["isError"] != true {
			t.Fatalf("resp[%d] isError = %v, want true", i, res["isError"])
		}
		sc := res["structuredContent"].(map[string]any)
		if sc["code"] != "RUNTIME_NOT_DETECTED" {
			t.Fatalf("resp[%d] code = %v, want RUNTIME_NOT_DETECTED", i, sc["code"])
		}
		assertContentMatchesStructured(t, res)
	}

	for _, idx := range []int{4, 5} {
		mrRes := resps[idx]["result"].(map[string]any)
		if mrRes["isError"] != false {
			t.Fatalf("merge_request_inspect[%d] failed without REX_BLOCK: %v", idx, mrRes)
		}
		sc := mrRes["structuredContent"].(map[string]any)
		if sc["head"] != "abc123" {
			t.Fatalf("merge_request_inspect[%d] head = %v, want abc123", idx, sc["head"])
		}
		assertContentMatchesStructured(t, mrRes)
	}
}

func TestAllFiveToolsHappyAndErrorPaths(t *testing.T) {
	kind := "permission"
	rt := &fakeRuntime{
		launchInfo: agentdomain.RuntimeInfo{
			Name:    "rex",
			Session: "sess-1",
			Window:  "win-1",
			Block:   "block-child",
		},
		readResult: agent.ReadResult{
			Location: agentdomain.RuntimeInfo{Name: "rex", Session: "sess-1", Window: "win-1", Block: "block-child"},
			Snapshot: shared.RexSnapshot{
				Records: []shared.RexRecord{
					{State: "blocked", Kind: &kind, UpdatedAt: "2026-12-01T10:00:00.000000Z"},
				},
			},
		},
	}
	fg := &fakeForge{
		err: mrdomain.NewError(mrdomain.ErrForgeUnavailable, "glab not logged in"),
	}
	srv := newTestServer(map[string]string{"REX_BLOCK": "block-caller"}, rt, fg)

	resps := runSession(t, srv,
		// 1: agent_new forwards relative cwd verbatim (no filepath.Abs)
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"agent_new","arguments":{"harness":"claude","model":"sonnet","prompt":"hi","cwd":"relative/dir"}}}`,
		// 2: agent_new invalid label starting with '-'
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"agent_new","arguments":{"harness":"claude","model":"sonnet","prompt":"hi","label":"-bad"}}}`,
		// 3: agent_send without submit succeeds
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"agent_send","arguments":{"id":"block-child","text":"y\r"}}}`,
		// 4: agent_send with submit on blocked agent returns isError BLOCKED + MCP hints
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"agent_send","arguments":{"id":"block-child","text":"next","submit":true}}}`,
		// 5: agent_inspect returns blocked state + MCP hints
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"agent_inspect","arguments":{"id":"block-child"}}}`,
		// 6: agent_close succeeds
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"agent_close","arguments":{"id":"block-child"}}}`,
		// 7: merge_request_inspect bad URL -> CallToolResult isError INVALID_ARGUMENT
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"merge_request_inspect","arguments":{"url":"http://bad"}}}`,
		// 8: merge_request_inspect forge error -> CallToolResult isError FORGE_UNAVAILABLE
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"merge_request_inspect","arguments":{"url":"https://gitlab.com/g/p/-/merge_requests/9"}}}`,
	)

	if len(resps) != 8 {
		t.Fatalf("len(resps) = %d, want 8", len(resps))
	}

	// Check 1: agent_new verbatim cwd
	if rt.launchSpec.Cwd != "relative/dir" {
		t.Fatalf("MCP agent_new cwd = %q, want verbatim %q", rt.launchSpec.Cwd, "relative/dir")
	}
	r1 := resps[0]["result"].(map[string]any)
	if r1["isError"] != false {
		t.Fatalf("agent_new failed: %v", r1)
	}
	assertContentMatchesStructured(t, r1)

	// Check 2: invalid label
	r2 := resps[1]["result"].(map[string]any)
	if r2["isError"] != true || r2["structuredContent"].(map[string]any)["code"] != "INVALID_ARGUMENT" {
		t.Fatalf("expected INVALID_ARGUMENT, got %v", r2)
	}

	// Check 3: agent_send without submit
	r3 := resps[2]["result"].(map[string]any)
	if r3["isError"] != false || rt.typedText != "y\r" {
		t.Fatalf("agent_send failed: %v, typed=%q", r3, rt.typedText)
	}

	// Check 4: agent_send blocked with MCP hint formatting
	r4 := resps[3]["result"].(map[string]any)
	if r4["isError"] != true {
		t.Fatalf("expected blocked error, got %v", r4)
	}
	sc4 := r4["structuredContent"].(map[string]any)
	if sc4["code"] != "BLOCKED" {
		t.Fatalf("code = %v, want BLOCKED", sc4["code"])
	}
	hints4 := sc4["hints"].([]any)
	if len(hints4) < 2 || hints4[1] != `agent_send {"id":"block-child","text":"<text>"}` {
		t.Fatalf("unexpected MCP blocked hints: %v", hints4)
	}
	assertContentMatchesStructured(t, r4)

	// Check 5: agent_inspect
	r5 := resps[4]["result"].(map[string]any)
	if r5["isError"] != false || r5["structuredContent"].(map[string]any)["state"] != "blocked" {
		t.Fatalf("unexpected inspect result: %v", r5)
	}

	// Check 6: agent_close
	r6 := resps[5]["result"].(map[string]any)
	if r6["isError"] != false {
		t.Fatalf("unexpected close result: %v", r6)
	}

	// Check 7: merge_request_inspect bad URL
	r7 := resps[6]["result"].(map[string]any)
	if r7["isError"] != true || r7["structuredContent"].(map[string]any)["code"] != "INVALID_ARGUMENT" {
		t.Fatalf("unexpected bad URL result: %v", r7)
	}

	// Check 8: merge_request_inspect forge unavailable
	r8 := resps[7]["result"].(map[string]any)
	if r8["isError"] != true || r8["structuredContent"].(map[string]any)["code"] != "FORGE_UNAVAILABLE" {
		t.Fatalf("unexpected forge error result: %v", r8)
	}
}

func TestProtocolErrors(t *testing.T) {
	srv := newTestServer(nil, &fakeRuntime{}, &fakeForge{})
	resps := runSession(t, srv,
		`{not-json`,
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"unknown/method"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"does_not_exist","arguments":{}}}`,
	)

	if len(resps) != 4 {
		t.Fatalf("len(resps) = %d, want 4", len(resps))
	}
	wantCodes := []float64{CodeParseError, CodeInvalidRequest, CodeMethodNotFound, CodeInvalidParams}
	for i, want := range wantCodes {
		errObj, ok := resps[i]["error"].(map[string]any)
		if !ok {
			t.Fatalf("resp[%d] missing error: %v", i, resps[i])
		}
		if errObj["code"] != want {
			t.Fatalf("resp[%d] code = %v, want %v", i, errObj["code"], want)
		}
	}
}

func TestServeReturnsPromptlyOnContextCancelWithOpenStdin(t *testing.T) {
	srv := newTestServer(nil, &fakeRuntime{}, &fakeForge{})
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()

	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- srv.Serve(ctx, pr, &out)
	}()

	// Cancel context while reader pipe remains open (simulating SIGTERM without stdin EOF).
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve returned error on context cancel: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Serve hung after context cancellation with open stdin")
	}
}

func assertContentMatchesStructured(t *testing.T, callRes map[string]any) {
	t.Helper()
	content := callRes["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("content len = %d, want 1", len(content))
	}
	first := content[0].(map[string]any)
	if first["type"] != "text" {
		t.Fatalf("content[0].type = %v, want text", first["type"])
	}
	text := first["text"].(string)
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		t.Fatalf("content[0].text is not valid JSON: %v (%q)", err, text)
	}
	gotText, _ := json.Marshal(parsed)
	wantSC, _ := json.Marshal(callRes["structuredContent"])
	if string(gotText) != string(wantSC) {
		t.Fatalf("content[0].text != structuredContent:\ntext: %s\nsc:   %s", gotText, wantSC)
	}
}
