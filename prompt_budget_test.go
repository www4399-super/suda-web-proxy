package main

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCompactsOldTurnsOnBothEndpoints(t *testing.T) {
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		t.Run(path, func(t *testing.T) {
			old := strings.Repeat("过期历史", 8000)
			messages := []message{
				{Role: "system", Content: "keep instructions"},
				{Role: "user", Content: "old user"},
				{Role: "assistant", Content: old},
				{Role: "user", Content: "older context still fits"},
				{Role: "assistant", Content: "keep this reply"},
				{Role: "user", Content: "latest question"},
			}
			var actualBytes int
			h := newHandler(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
				var p upstreamRequest
				if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
					t.Fatal(err)
				}
				actualBytes = len(p.Content)
				if actualBytes > sudaContentBudget || strings.Contains(p.Content, "old user") ||
					!strings.Contains(p.Content, "keep instructions") || !strings.Contains(p.Content, "keep this reply") ||
					!strings.Contains(p.Content, "latest question") {
					t.Fatal("unexpected content after trimming")
				}
				return mockSSE(t, "ok"), nil
			})}, endpoint)
			field := "messages"
			if path == "/v1/responses" {
				field = "input"
			}
			input, _ := json.Marshal(map[string]any{"model": model, field: messages})
			w := invoke(h, "POST", path, "test-key", string(input))
			headers := w.Result().Header
			original, _ := strconv.Atoi(headers.Get("X-SUDA-Context-Original-Bytes"))
			if w.Code != 200 || headers.Get("X-SUDA-Context-Trimmed") != "true" ||
				headers.Get("X-SUDA-Context-Bytes") != strconv.Itoa(actualBytes) ||
				headers.Get("X-SUDA-Context-Budget") != strconv.Itoa(sudaContentBudget) || original <= sudaContentBudget {
				t.Fatalf("status=%d headers=%v", w.Code, headers)
			}
		})
	}
}

func TestLargeToolResultKeepsCurrentTurn(t *testing.T) {
	call := toolCall{ID: "call-current", Type: "function"}
	call.Function.Name, call.Function.Arguments = "read", "{}"
	answer := "BEGIN-" + strings.Repeat("目录", 15000) + "-END"
	request := completionRequest{Messages: []message{
		{Role: "system", Content: "keep instructions"},
		{Role: "user", Content: "use result"},
		{Role: "assistant", ToolCalls: []toolCall{call}},
		{Role: "tool", ToolCallID: call.ID, Content: answer},
	}}
	content, err := fitPrompt(request, toolSelection{})
	if err != nil || len(content.content) > sudaContentBudget || !utf8.ValidString(content.content) {
		t.Fatalf("could not fit tool result: %v", err)
	}
	for _, marker := range []string{"keep instructions", "use result", `"tool_call_id":"call-current"`, "BEGIN-", "-END", "Tool output shortened"} {
		if !strings.Contains(content.content, marker) {
			t.Fatalf("lost %q", marker)
		}
	}
	if request.Messages[3].Content != answer {
		t.Fatal("modified the original tool result")
	}
}

func TestSafeTurnBoundariesDoNotSplitToolResult(t *testing.T) {
	messages := []message{
		{Role: "user", Content: "first"},
		{Role: "assistant", ToolCalls: []toolCall{{ID: "call-1"}}},
		{Role: "user", Content: "before output"},
		{Role: "tool", ToolCallID: "call-1"},
		{Role: "user", Content: "after output"},
	}
	if got := safeTurnBoundaries(messages); !reflect.DeepEqual(got, []int{0, 4}) {
		t.Fatalf("got %v", got)
	}
}

func TestOverBudgetCurrentPromptReturnsErrorBeforeRequest(t *testing.T) {
	h := newHandler(&http.Client{Transport: testTransport(func(_ *http.Request) (*http.Response, error) {
		t.Fatal("oversize text was sent to SUDA")
		return nil, nil
	})}, endpoint)
	long := strings.Repeat("字", sudaContentBudget/3+1)
	body, _ := json.Marshal(completionRequest{Model: model, Messages: []message{{Role: "user", Content: long}}})
	w := invoke(h, "POST", "/v1/chat/completions", "test-key", string(body))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "context_length_exceeded") ||
		w.Header().Get("X-SUDA-Context-Original-Bytes") != strconv.Itoa(len(long)) {
		t.Fatalf("status=%d bytes=%s body=%s", w.Code, w.Header().Get("X-SUDA-Context-Original-Bytes"), w.Body)
	}
}

func TestSQL1406IsAnErrorNotAssistantText(t *testing.T) {
	const diagnostic = `(1406, "Data too long for column 'content' at row 1")`
	cases := []struct {
		name string
		resp func(*testing.T) *http.Response
		code int
	}{
		{"json error", func(t *testing.T) *http.Response {
			body, err := json.Marshal(map[string]any{"code": 500, "message": diagnostic})
			if err != nil {
				t.Fatal(err)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(body)))}
		}, 400},
		{"diagnostic delta", func(t *testing.T) *http.Response { return mockSSE(t, diagnostic) }, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandler(&http.Client{Transport: testTransport(func(_ *http.Request) (*http.Response, error) {
				return tc.resp(t), nil
			})}, endpoint)
			w := invoke(h, "POST", "/v1/chat/completions", "test-key", `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hello"}],"stream":true}`)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), "context_length_exceeded") ||
				strings.Contains(w.Body.String(), "1406") || strings.Contains(w.Body.String(), "[DONE]") {
				t.Fatalf("status=%d body=%s", w.Code, w.Body)
			}
		})
	}
}
