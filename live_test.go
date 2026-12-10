package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLiveCompletion(t *testing.T) {
	token := strings.TrimSpace(os.Getenv("SUDA_LIVE_TOKEN"))
	if token == "" {
		t.Skip("set SUDA_LIVE_TOKEN to run against SUDA")
	}
	handler := newHandler(upstreamClient(time.Minute), endpoint)
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			payload := fmt.Sprintf(`{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"请只回复：联调成功"}],"stream":%t}`, stream)
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("proxy returned HTTP %d: %s", w.Code, w.Body.String())
			}
			if stream {
				body := w.Body.String()
				if !strings.HasSuffix(body, "data: [DONE]\n\n") ||
					!strings.Contains(body, `"finish_reason":"stop"`) ||
					!strings.Contains(body, `"content":`) {
					t.Fatal("stream must contain text and a clean termination")
				}
				return
			}
			var reply struct {
				Choices []struct {
					Message message
				}
			}
			if json.Unmarshal(w.Body.Bytes(), &reply) != nil ||
				len(reply.Choices) != 1 || reply.Choices[0].Message.Content == "" {
				t.Fatal("response must contain assistant text")
			}
		})
	}
}
