package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func mockSSE(t *testing.T, text string) *http.Response {
	t.Helper()
	delta, err := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"delta": map[string]string{"type": "text", "content": text},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("data: %s\n\nevent: flag\ndata: DONE\n\n", delta)
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func invoke(h http.Handler, method, target, key, data string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, target, strings.NewReader(data))
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestResponsesTextAndContinuation(t *testing.T) {
	var content string
	h := newHandler(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var p upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		content = p.Content
		return mockSSE(t, "sample reply"), nil
	})}, endpoint)
	w := invoke(h, "POST", "/v1/responses", "owner", `{"model":"deepseek-v4-flash","instructions":"request scoped","input":"first message"}`)
	var first responseObject
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil ||
		first.Status != "completed" || len(first.Output) != 1 || first.Usage != nil {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	next := fmt.Sprintf(`{"model":"deepseek-v4-flash","previous_response_id":%q,"input":"follow-up","stream":true,"store":false}`, first.ID)
	w = invoke(h, "POST", "/v1/responses", "other-owner", next)
	if w.Code != 404 {
		t.Fatalf("response visible to another API key: %d", w.Code)
	}
	w = invoke(h, "POST", "/v1/responses", "owner", next)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "event: response.output_text.delta") ||
		!strings.Contains(w.Body.String(), "event: response.completed") || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatalf("unexpected SSE: %d %s", w.Code, w.Body.String())
	}
	for _, text := range []string{"first message", "sample reply", "follow-up"} {
		if !strings.Contains(content, text) {
			t.Fatalf("combined history missing %q", text)
		}
	}
	if strings.Contains(content, "request scoped") {
		t.Fatal("request-scoped instructions were retained")
	}
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if !strings.HasPrefix(line, "data: ") || !strings.Contains(line, `"type":"response.completed"`) {
			continue
		}
		var done struct{ Response responseObject }
		if err := json.Unmarshal([]byte(line[len("data: "):]), &done); err != nil {
			t.Fatal(err)
		}
		check := invoke(h, "POST", "/v1/responses", "owner", strings.Replace(next, first.ID, done.Response.ID, 1))
		if check.Code != 404 || done.Response.Store {
			t.Fatalf("store:false unexpectedly retained: %d", check.Code)
		}
	}
}

func TestResponsesFunctionLoop(t *testing.T) {
	calls := 0
	h := newHandler(&http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var p upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		if calls == 1 {
			if !strings.Contains(p.Content, "You must generate a tool call") {
				t.Fatal("forced tool choice was not applied")
			}
			return mockSSE(t, `{"type":"tool_calls","calls":[{"name":"lookup","arguments":{"x":1}}]}`), nil
		}
		if !strings.Contains(p.Content, "lookup-result") || !strings.Contains(p.Content, `"tool_call_id"`) {
			t.Fatal("tool result was not forwarded")
		}
		return mockSSE(t, "finished"), nil
	})}, endpoint)
	w := invoke(h, "POST", "/v1/responses", "owner",
		`{"model":"deepseek-v4-flash","input":"call lookup","stream":true,"tools":[{"type":"function","name":"lookup"}],"tool_choice":{"type":"function","name":"lookup"}}`)
	var result responseObject
	for _, line := range strings.Split(w.Body.String(), "\n") {
		if strings.HasPrefix(line, "data: ") && strings.Contains(line, `"type":"response.completed"`) {
			var event struct{ Response responseObject }
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &event); err != nil {
				t.Fatal(err)
			}
			result = event.Response
		}
	}
	if w.Code != 200 || len(result.Output) != 1 || result.Output[0]["type"] != "function_call" ||
		!strings.Contains(w.Body.String(), "event: response.function_call_arguments.delta") {
		t.Fatalf("unexpected tool response: %d %s", w.Code, w.Body.String())
	}
	data := fmt.Sprintf(`{"model":"deepseek-v4-flash","previous_response_id":%q,"input":[{"type":"function_call_output","call_id":%q,"output":"lookup-result"}]}`,
		result.ID, result.Output[0]["call_id"])
	w = invoke(h, "POST", "/v1/responses", "owner", data)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "finished") || calls != 2 {
		t.Fatalf("tool continuation failed: %d %s", w.Code, w.Body.String())
	}
}

func TestResponseStoreBoundedAndExpires(t *testing.T) {
	s := newResponseStore()
	now := time.Now()
	s.now = func() time.Time { return now }
	owner := sha256.Sum256([]byte("owner"))
	history := []message{{Role: "user", Content: "hello"}}
	for i := 0; i <= maxResponseCount; i++ {
		s.remember(fmt.Sprint(i), owner, history)
		now = now.Add(time.Millisecond)
	}
	if len(s.entries) != maxResponseCount {
		t.Fatalf("wrong cache size: %d", len(s.entries))
	}
	if _, ok := s.load("0", owner); ok {
		t.Fatal("oldest entry was not evicted")
	}
	now = now.Add(responseTTL)
	if _, ok := s.load("1", owner); ok {
		t.Fatal("expired entry was available")
	}
}

func TestModelsDetail(t *testing.T) {
	h := newHandler(nil, endpoint)
	for _, tc := range []struct {
		path   string
		status int
	}{
		{"/v1/models", 200}, {"/v1/models/deepseek-v4-flash", 200}, {"/v1/models/unknown", 404},
	} {
		w := invoke(h, "GET", tc.path, "client", "")
		if w.Code != tc.status {
			t.Fatalf("%s: got %d", tc.path, w.Code)
		}
	}
}

func TestResponsesUpstreamFailure(t *testing.T) {
	cases := []struct {
		name      string
		roundTrip testTransport
		status    int
		marker    string
	}{
		{"timeout", func(*http.Request) (*http.Response, error) {
			return nil, context.DeadlineExceeded
		}, 504, "SUDA request timed out"},
		{"truncated", func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader("data: {}\n\n"))}, nil
		}, 200, "event: response.failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandler(&http.Client{Transport: tc.roundTrip}, endpoint)
			w := invoke(h, "POST", "/v1/responses", "owner", `{"model":"deepseek-v4-flash","input":"hello","stream":true}`)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.marker) ||
				strings.Contains(w.Body.String(), "event: response.completed") {
				t.Fatalf("unexpected response: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
