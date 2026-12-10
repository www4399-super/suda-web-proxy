package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToolCompletion(t *testing.T) {
	const priorCall = "call_previous"
	client := &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var payload upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		for _, needle := range []string{`"tool_call_id":"call_previous"`, `"role":"tool"`, `"name":"write"`, "text from read tool"} {
			if !strings.Contains(payload.Content, needle) {
				t.Fatalf("upstream prompt missing %s", needle)
			}
		}
		result := `{"type":"tool_calls","calls":[{"name":"write","arguments":{"path":"output.txt","data":"text from read tool"}}]}`
		delta, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
			"delta": map[string]string{"type": "text", "content": result},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf("data: %s\n\nevent: flag\ndata: DONE\n\n", delta)
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}

	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			input := fmt.Sprintf(`{
				"model":"deepseek-v4-flash", "stream":%t,
				"messages":[
					{"role":"user","content":"Copy the file"},
					{"role":"assistant","content":null,"tool_calls":[{"id":%q,"type":"function","function":{"name":"read","arguments":"{}"}}]},
					{"role":"tool","content":"text from read tool","tool_call_id":%q}
				],
				"tools":[{"type":"function","function":{"name":"write","parameters":{"type":"object"}}}],
				"tool_choice":{"type":"function","function":{"name":"write"}}
			}`, stream, priorCall, priorCall)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(input))
			req.Header.Set("Authorization", "Bearer test-credential")
			w := httptest.NewRecorder()
			newHandler(client, endpoint).ServeHTTP(w, req)
			body := w.Body.String()
			if w.Code != http.StatusOK ||
				!strings.Contains(body, `"finish_reason":"tool_calls"`) ||
				!strings.Contains(body, `"name":"write"`) ||
				!strings.Contains(body, `"arguments":"{`) ||
				(strings.Contains(body, "data: [DONE]") != stream) {
				t.Fatalf("unexpected HTTP %d: %s", w.Code, body)
			}
		})
	}
}

func TestToolResponseRejectsInvalidCalls(t *testing.T) {
	selection := toolSelection{names: map[string]bool{"read": true}, required: true}
	for _, text := range []string{
		`{"type":"tool_calls","calls":[{"name":"bash","arguments":{}}]}`,
		`{"type":"tool_calls","calls":[{"name":"read","arguments":[]}]}`,
		`{"type":"tool_calls","calls":[{"name":"read","arguments":{}},{"name":"read","arguments":{}}]}`,
		`{"type":"answer","content":"text"}`,
	} {
		if _, calls, err := selection.parse(text, "test"); err == nil || len(calls) != 0 {
			t.Fatalf("accepted %s", text)
		}
	}
}

func TestStrictToolSchema(t *testing.T) {
	var input completionRequest
	const body = `{"tools":[{"type":"function","function":{
		"name":"read","strict":true,"parameters":{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}
	}}]}`
	if err := json.Unmarshal([]byte(body), &input); err != nil {
		t.Fatal(err)
	}
	tools, err := selectTools(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args   string
		accept bool
	}{
		{`{"path":"sample.txt"}`, true},
		{`{}`, false},
		{`{"path":123}`, false},
		{`{"path":"sample.txt","other":true}`, false},
	} {
		reply := `{"type":"tool_calls","calls":[{"name":"read","arguments":` + tc.args + `}]}`
		if _, _, err := tools.parse(reply, "test"); (err == nil) != tc.accept {
			t.Fatalf("args %s: %v", tc.args, err)
		}
	}
	input.Tools[0].Function.Parameters = json.RawMessage(`{"$ref":"file:///untrusted"}`)
	if _, err := selectTools(input); err == nil {
		t.Fatal("accepted an external schema reference")
	}
}
