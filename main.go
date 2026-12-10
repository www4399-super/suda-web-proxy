package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	model          = "deepseek-v4-flash"
	endpoint       = "https://sdai.suda.edu.cn/backend/api/chat/start"
	maxEventBytes  = 1024 * 1024
	maxAnswerBytes = 8 * 1024 * 1024
)

type message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

func (m *message) UnmarshalJSON(data []byte) error {
	var input struct {
		Role       string          `json:"role"`
		Content    json.RawMessage `json:"content"`
		ToolCalls  []toolCall      `json:"tool_calls"`
		ToolCallID string          `json:"tool_call_id"`
	}
	if err := json.Unmarshal(data, &input); err != nil {
		return err
	}
	*m = message{Role: input.Role, ToolCalls: input.ToolCalls, ToolCallID: input.ToolCallID}
	if len(input.Content) == 0 || string(input.Content) == "null" {
		if input.Role == "assistant" && len(input.ToolCalls) != 0 {
			return nil
		}
		return errors.New("message content is required")
	}
	if input.Content[0] == '"' {
		return json.Unmarshal(input.Content, &m.Content)
	}
	var parts []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(input.Content, &parts); err != nil || len(parts) == 0 {
		return errors.New("message content must be text or an array of text parts")
	}
	var content strings.Builder
	for _, part := range parts {
		if part.Type != "text" || part.Text == nil {
			return errors.New("only text message parts are supported")
		}
		content.WriteString(*part.Text)
	}
	m.Content = content.String()
	return nil
}

type completionRequest struct {
	Model          string            `json:"model"`
	Messages       []message         `json:"messages"`
	Stream         bool              `json:"stream"`
	N              int               `json:"n"`
	Tools          []functionTool    `json:"tools"`
	ToolChoice     json.RawMessage   `json:"tool_choice"`
	ParallelTools  *bool             `json:"parallel_tool_calls"`
	Functions      []json.RawMessage `json:"functions"`
	Modalities     []string          `json:"modalities"`
	ResponseFormat struct {
		Type string `json:"type"`
	} `json:"response_format"`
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
	} else if status == http.StatusTooManyRequests {
		kind = "rate_limit_error"
	} else if status >= 500 {
		kind = "server_error"
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"message": message, "type": kind}})
}

func chatContent(messages []message) (string, error) {
	if len(messages) == 1 {
		return messages[0].Content, nil
	}
	history, err := json.Marshal(messages)
	return "以下是按时间排序的对话记录。请结合上下文继续对话。\n" + string(history), err
}

func validateMessages(messages []message) error {
	if len(messages) == 0 {
		return errors.New("messages must not be empty")
	}
	last := messages[len(messages)-1]
	if last.Role != "tool" && (last.Role != "user" || strings.TrimSpace(last.Content) == "") {
		return errors.New("messages must end with a user message or tool result")
	}
	for _, msg := range messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant":
		case "tool":
			if msg.ToolCallID == "" {
				return errors.New("tool result must include tool_call_id")
			}
		default:
			return errors.New("unsupported message role")
		}
	}
	return nil
}

func readEvents(reader io.Reader, emit func(string) error) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 4096), maxEventBytes)
	event := ""
	var data []string
	var eventBytes, answerBytes int
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimPrefix(line[len("event:"):], " ")
		case strings.HasPrefix(line, "data:"):
			eventBytes += len(line)
			if eventBytes > maxEventBytes {
				return fmt.Errorf("upstream event too large")
			}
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
						answerBytes += len(delta.Content)
						if answerBytes > maxAnswerBytes {
							return fmt.Errorf("upstream answer too large")
						}
						if err := emit(delta.Content); err != nil {
							return err
						}
					}
				}
			}
			event, data, eventBytes = "", nil, 0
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
		case "/healthz", "/v1/models":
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
		if r.URL.Path == "/healthz" {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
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
	err := decoder.Decode(&request)
	if err == nil {
		if trailing := decoder.Decode(new(any)); trailing != io.EOF {
			err = trailing
			if err == nil {
				err = errors.New("multiple JSON values")
			}
		}
	}
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			apiError(w, http.StatusRequestEntityTooLarge, "request exceeds 1 MiB")
			return
		}
		apiError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if request.Model != model {
		apiError(w, http.StatusBadRequest, "unsupported model")
		return
	}
	if request.N < 0 || request.N > 1 || len(request.Functions) != 0 ||
		(request.ResponseFormat.Type != "" && request.ResponseFormat.Type != "text") ||
		(len(request.Modalities) != 0 && (len(request.Modalities) != 1 || request.Modalities[0] != "text")) {
		apiError(w, http.StatusBadRequest, "only one completion with text output is supported")
		return
	}
	if err := validateMessages(request.Messages); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	tools, err := selectTools(request)
	if err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	content, err := tools.prompt(request)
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
		if errors.Is(err, context.DeadlineExceeded) {
			apiError(w, http.StatusGatewayTimeout, "SUDA request timed out")
			return
		}
		apiError(w, http.StatusBadGateway, "could not reach SUDA")
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		apiError(w, resp.StatusCode, "SUDA rejected the credential")
		return
	case http.StatusTooManyRequests:
		rateLimitError(w, resp)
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
				rateLimitError(w, resp)
				return
			}
		}
		apiError(w, http.StatusBadGateway, "SUDA did not return an event stream")
		return
	}
	id, created := "chatcmpl-"+uuid, time.Now().Unix()
	if request.Stream && len(tools.names) == 0 {
		streamCompletion(w, resp.Body, id, created)
		return
	}
	var answer strings.Builder
	if err := readEvents(resp.Body, func(text string) error {
		answer.WriteString(text)
		return nil
	}); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			apiError(w, http.StatusGatewayTimeout, "SUDA request timed out")
			return
		}
		apiError(w, http.StatusBadGateway, "invalid or incomplete SUDA event stream")
		return
	}
	text := answer.String()
	var calls []toolCall
	if len(tools.names) != 0 {
		text, calls, err = tools.parse(text, uuid)
		if err != nil {
			apiError(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	finish := "stop"
	output := map[string]any{"role": "assistant", "content": text}
	if len(calls) != 0 {
		output["content"], output["tool_calls"] = nil, calls
		finish = "tool_calls"
	}
	if request.Stream {
		writeCompletionStream(w, id, created, func(emit func(any, any) error) (string, error) {
			if len(calls) == 0 {
				return finish, emit(map[string]string{"content": text}, nil)
			}
			for i, call := range calls {
				chunk := struct {
					Index int `json:"index"`
					toolCall
				}{i, call}
				if err := emit(map[string]any{"tool_calls": []any{chunk}}, nil); err != nil {
					return finish, err
				}
			}
			return finish, nil
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "created": created, "model": model, "object": "chat.completion",
		"choices": []any{map[string]any{"index": 0, "message": output, "finish_reason": finish}},
	})
}

func rateLimitError(w http.ResponseWriter, upstream *http.Response) {
	if retryAfter := upstream.Header.Get("Retry-After"); retryAfter != "" {
		w.Header().Set("Retry-After", retryAfter)
	}
	apiError(w, http.StatusTooManyRequests, "SUDA rate limit reached")
}

func streamCompletion(w http.ResponseWriter, body io.Reader, id string, created int64) {
	writeCompletionStream(w, id, created, func(emit func(any, any) error) (string, error) {
		return "stop", readEvents(body, func(text string) error {
			return emit(map[string]string{"content": text}, nil)
		})
	})
}

func writeCompletionStream(w http.ResponseWriter, id string, created int64, produce func(func(any, any) error) (string, error)) {
	controller := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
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
	chunk := func(delta any, finish any) error {
		return send(map[string]any{
			"id": id, "created": created, "model": model, "object": "chat.completion.chunk",
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
	}
	if err := chunk(map[string]string{"role": "assistant"}, nil); err != nil {
		return
	}
	finish, err := produce(chunk)
	if err != nil {
		_ = send(map[string]any{"error": map[string]string{"message": "incomplete SUDA event stream", "type": "server_error"}})
		return
	}
	if err := chunk(map[string]string{}, finish); err == nil {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		_ = controller.Flush()
	}
}

func upstreamClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func main() {
	port := flag.Int("port", 8080, "local port on 127.0.0.1")
	timeout := flag.Duration("upstream-timeout", 5*time.Minute, "overall timeout per upstream request")
	flag.Parse()
	if *port < 1 || *port > 65535 || *timeout <= 0 {
		log.Fatal("port must be between 1 and 65535 and upstream timeout must be positive")
	}
	client := upstreamClient(*timeout)
	server := &http.Server{
		Addr: fmt.Sprintf("127.0.0.1:%d", *port), Handler: newHandler(client, endpoint),
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 90 * time.Second, WriteTimeout: *timeout + 35*time.Second,
	}
	log.Printf("SUDA OpenAI gateway: http://%s/v1", server.Addr)
	log.Fatal(server.ListenAndServe())
}
