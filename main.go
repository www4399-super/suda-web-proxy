package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	model    = "deepseek-v4-flash"
	endpoint = "https://sdai.suda.edu.cn/backend/api/chat/start"
)

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type completionRequest struct {
	Model    string    `json:"model"`
	Messages []message `json:"messages"`
	Stream   bool      `json:"stream"`
}

type upstreamRequest struct {
	Content        string `json:"content"`
	FromUUID       string `json:"from_uuid"`
	UUID           string `json:"uuid"`
	KnowledgeBases []int  `json:"kb_tid_list"`
	ModelID        int    `json:"model_id"`
	Think          int    `json:"think"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(value)
}

func apiError(w http.ResponseWriter, status int, message string) {
	kind := "invalid_request_error"
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		kind = "authentication_error"
	} else if status >= 500 {
		kind = "server_error"
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": message, "type": kind}})
}

func chatContent(messages []message) (string, error) {
	if len(messages) == 0 || messages[len(messages)-1].Role != "user" || strings.TrimSpace(messages[len(messages)-1].Content) == "" {
		return "", fmt.Errorf("messages must end with a non-empty user message")
	}
	if len(messages) == 1 {
		return messages[0].Content, nil
	}
	for _, msg := range messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant":
		default:
			return "", fmt.Errorf("unsupported message role")
		}
	}
	history, err := json.Marshal(messages)
	return "以下是按时间排序的对话记录。请结合上下文回答最后一条用户消息。\n" + string(history), err
}

func readEvents(reader io.Reader, emit func(string) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	event := ""
	var data []string
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimPrefix(line[len("event:"):], " ")
		case strings.HasPrefix(line, "data:"):
			data = append(data, strings.TrimPrefix(line[len("data:"):], " "))
		case line == "":
			payload := strings.Join(data, "\n")
			switch event {
			case "flag":
				if payload == "DONE" {
					return nil
				}
			case "error":
				return fmt.Errorf("upstream reported an error")
			case "", "message":
				if payload == "" {
					break
				}
				var chunk struct {
					Choices []struct {
						Delta struct {
							Content string `json:"content"`
							Type    string `json:"type"`
						} `json:"delta"`
					} `json:"choices"`
				}
				if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
					return err
				}
				for _, choice := range chunk.Choices {
					delta := choice.Delta
					if delta.Content != "" && (delta.Type == "" || delta.Type == "text") {
						if err := emit(delta.Content); err != nil {
							return err
						}
					}
				}
			}
			event, data = "", nil
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}

func newHandler(client *http.Client, upstream string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := ""
		switch r.URL.Path {
		case "/v1/models":
			method = http.MethodGet
		case "/v1/chat/completions":
			method = http.MethodPost
		default:
			apiError(w, http.StatusNotFound, "unknown endpoint")
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			apiError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		auth := strings.Fields(r.Header.Get("Authorization"))
		if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") {
			apiError(w, http.StatusUnauthorized, "provide your own SUDA Bearer credential")
			return
		}
		if r.URL.Path == "/v1/models" {
			writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": []any{
				map[string]any{"id": model, "object": "model", "created": 0, "owned_by": "suda"},
			}})
			return
		}
		complete(w, r, client, upstream, auth[1])
	})
}

func complete(w http.ResponseWriter, r *http.Request, client *http.Client, upstream, token string) {
	var request completionRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024*1024))
	if decoder.Decode(&request) != nil || decoder.Decode(new(any)) != io.EOF {
		apiError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if request.Model != model {
		apiError(w, http.StatusBadRequest, "unsupported model")
		return
	}
	content, err := chatContent(request.Messages)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		apiError(w, http.StatusInternalServerError, "could not generate request ID")
		return
	}
	random[6] = random[6]&0x0f | 0x40
	random[8] = random[8]&0x3f | 0x80
	uuid := fmt.Sprintf("%x-%x-%x-%x-%x", random[:4], random[4:6], random[6:8], random[8:10], random[10:])
	payload, err := json.Marshal(upstreamRequest{Content: content, UUID: uuid, KnowledgeBases: []int{}, ModelID: 10})
	if err != nil {
		apiError(w, http.StatusInternalServerError, "could not encode upstream request")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, upstream, bytes.NewReader(payload))
	if err != nil {
		apiError(w, http.StatusInternalServerError, "could not create upstream request")
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		apiError(w, http.StatusBadGateway, "could not reach SUDA")
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		apiError(w, resp.StatusCode, "SUDA rejected the credential")
		return
	case http.StatusTooManyRequests:
		apiError(w, resp.StatusCode, "SUDA rate limit reached")
		return
	case http.StatusOK:
	default:
		apiError(w, http.StatusBadGateway, "SUDA rejected the chat request")
		return
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if strings.TrimSpace(mediaType) != "text/event-stream" {
		var upstreamError struct {
			Code int `json:"code"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&upstreamError) == nil {
			switch upstreamError.Code {
			case http.StatusUnauthorized, http.StatusForbidden:
				apiError(w, upstreamError.Code, "SUDA rejected the credential")
				return
			case http.StatusTooManyRequests:
				apiError(w, upstreamError.Code, "SUDA rate limit reached")
				return
			}
		}
		apiError(w, http.StatusBadGateway, "SUDA did not return an event stream")
		return
	}
	id, created := "chatcmpl-"+uuid, time.Now().Unix()
	if request.Stream {
		streamCompletion(w, resp.Body, id, created)
		return
	}
	var answer strings.Builder
	if err := readEvents(resp.Body, func(text string) error {
		if answer.Len()+len(text) > 8*1024*1024 {
			return fmt.Errorf("response too large")
		}
		answer.WriteString(text)
		return nil
	}); err != nil {
		apiError(w, http.StatusBadGateway, "invalid or incomplete SUDA event stream")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "created": created, "model": model, "object": "chat.completion",
		"choices": []any{map[string]any{"index": 0, "message": message{Role: "assistant", Content: answer.String()}, "finish_reason": "stop"}},
	})
}

func streamCompletion(w http.ResponseWriter, body io.Reader, id string, created int64) {
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	send := func(value any) error {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
			return err
		}
		return controller.Flush()
	}
	chunk := func(delta map[string]string, finish any) error {
		return send(map[string]any{
			"id": id, "created": created, "model": model, "object": "chat.completion.chunk",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
	}
	if err := chunk(map[string]string{"role": "assistant"}, nil); err != nil {
		return
	}
	if err := readEvents(body, func(text string) error {
		return chunk(map[string]string{"content": text}, nil)
	}); err != nil {
		_ = send(map[string]any{"error": map[string]string{"message": "incomplete SUDA event stream", "type": "server_error"}})
		return
	}
	if err := chunk(map[string]string{}, "stop"); err == nil {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		_ = controller.Flush()
	}
}

func main() {
	client := &http.Client{
		Timeout:       5 * time.Minute,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	server := &http.Server{
		Addr: "127.0.0.1:8080", Handler: newHandler(client, endpoint),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 90 * time.Second,
	}
	log.Printf("SUDA OpenAI gateway: http://%s/v1", server.Addr)
	log.Fatal(server.ListenAndServe())
}
