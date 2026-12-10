package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCompletion(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		var payload upstreamRequest
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.URL.String() != endpoint ||
			r.Header.Get("Authorization") != "Bearer test-credential" ||
			payload.ModelID != 10 || payload.Content != "你好" ||
			payload.UUID == "" || payload.FromUUID != "" || payload.KnowledgeBases == nil {
			t.Fatal("unexpected upstream request")
		}
		body := "event: message\ndata: {\"choices\":[{\"delta\":{\"content\":\"你好\",\"type\":\"text\"}}]}\n\n" +
			"event: finish\ndata: {}\n\nevent: flag\ndata: DONE\n\n"
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for _, stream := range []string{"true", "false"} {
		input := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}],"stream":` + stream + "}"
		req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(input))
		req.Header.Set("Authorization", "Bearer test-credential")
		w := httptest.NewRecorder()
		newHandler(client, endpoint).ServeHTTP(w, req)
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `"content":"你好"`) ||
			(strings.Contains(body, "data: [DONE]") != (stream == "true")) {
			t.Fatalf("stream=%s: %d %s", stream, w.Code, body)
		}
	}
}

func TestMissingCredential(t *testing.T) {
	w := httptest.NewRecorder()
	newHandler(nil, endpoint).ServeHTTP(w, httptest.NewRequest("GET", "/v1/models", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", w.Code)
	}
}

func TestUpstreamUnauthorizedInHTTP200(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"code":401,"message":"Unauthorized","data":{},"standard_message":"Unauthorized"}`)),
		}, nil
	})}
	input := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(input))
	req.Header.Set("Authorization", "Bearer invalid-test-credential")
	w := httptest.NewRecorder()
	newHandler(client, endpoint).ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "authentication_error") {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestMessageContentParts(t *testing.T) {
	var msg message
	if err := json.Unmarshal([]byte(`{"role":"user","content":[{"type":"text","text":"你"},{"type":"text","text":"好"}]}`), &msg); err != nil || msg.Content != "你好" {
		t.Fatalf("content=%q, err=%v", msg.Content, err)
	}
	if err := json.Unmarshal([]byte(`{"role":"user","content":[{"type":"image_url"}]}`), &msg); err == nil {
		t.Fatal("accepted non-text input")
	}
}

func TestUpstreamRateLimit(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: 429,
			Header:     http.Header{"Retry-After": {"10"}},
			Body:       io.NopCloser(strings.NewReader("")),
		}, nil
	})}
	input := `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"你好"}]}`
	req := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(input))
	req.Header.Set("Authorization", "Bearer test-credential")
	w := httptest.NewRecorder()
	newHandler(client, endpoint).ServeHTTP(w, req)
	if w.Code != 429 || w.Header().Get("Retry-After") != "10" || !strings.Contains(w.Body.String(), "rate_limit_error") {
		t.Fatalf("got %d %s", w.Code, w.Body.String())
	}
}

func TestTruncatedStream(t *testing.T) {
	stream := "event: message\ndata: {\"choices\":[{\"delta\":{\"content\":\"部分回复\",\"type\":\"text\"}}]}\n\n"
	w := httptest.NewRecorder()
	streamCompletion(w, strings.NewReader(stream), "chatcmpl-test", 1)
	body := w.Body.String()
	if !strings.Contains(body, "部分回复") || !strings.Contains(body, "server_error") || strings.Contains(body, "[DONE]") {
		t.Fatalf("unexpected output %s", body)
	}
}
