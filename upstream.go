package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type upstreamRequest struct {
	Content        string `json:"content"`
	FromUUID       string `json:"from_uuid"`
	UUID           string `json:"uuid"`
	KnowledgeBases []int  `json:"kb_tid_list"`
	ModelID        int    `json:"model_id"`
	Think          int    `json:"think"`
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
				if isSUDAContentLimit(payload) {
					return errSUDAContentLimit
				}
				return fmt.Errorf("upstream reported an error")
			case "", "message":
				if payload == "" {
					break
				}
				if !strings.Contains(payload, `"choices"`) && isSUDAContentLimit(payload) {
					return errSUDAContentLimit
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
					diagnostic := strings.TrimSpace(delta.Content)
					if strings.HasPrefix(diagnostic, "(1406,") && isSUDAContentLimit(diagnostic) {
						return errSUDAContentLimit
					}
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

func upstreamClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout:       timeout,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
}

const (
	endpoint       = "https://sdai.suda.edu.cn/backend/api/chat/start"
	profileURL     = "https://sdai.suda.edu.cn/backend/api/user/info"
	ssoURL         = "https://sdai.suda.edu.cn/backend/api/user/suda_sso"
	maxEventBytes  = 1024 * 1024
	maxAnswerBytes = 8 * 1024 * 1024
)

type upstreamAPI struct {
	client  *http.Client
	chatURL string
	infoURL string
}

func (u upstreamAPI) openChat(ctx context.Context, cred credential, content, uuid string) (io.ReadCloser, *apiProblem) {
	token := cred.token
	if token == "" {
		return nil, reauthProblem()
	}
	body, problem := u.chat(ctx, token, content, uuid)
	if problem == nil || problem.status != http.StatusUnauthorized || cred.manager == nil {
		return body, problem
	}
	replacement := cred.manager.current()
	if replacement != "" && replacement != token && ctx.Err() == nil {
		body, problem = u.chat(ctx, replacement, content, uuid)
		if problem == nil || problem.status != http.StatusUnauthorized {
			return body, problem
		}
	}
	return nil, reauthProblem()
}

func (u upstreamAPI) chat(ctx context.Context, token, content, uuid string) (io.ReadCloser, *apiProblem) {
	payload, err := json.Marshal(upstreamRequest{Content: content, UUID: uuid, KnowledgeBases: []int{}, ModelID: 10})
	if err != nil {
		return nil, problemAt(500, "could not encode upstream request")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.chatURL, bytes.NewReader(payload))
	if err != nil {
		return nil, problemAt(500, "could not create upstream request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := u.client.Do(req)
	if err != nil {
		return nil, upstreamFailure(err, "could not reach SUDA")
	}
	mediaType, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if resp.StatusCode == http.StatusOK && strings.EqualFold(strings.TrimSpace(mediaType), "text/event-stream") {
		return resp.Body, nil
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if isSUDAContentLimit(string(raw)) {
		return nil, contentLimitProblem()
	}
	if code == http.StatusOK {
		var envelope struct {
			Code int `json:"code"`
		}
		if json.Unmarshal(raw, &envelope) == nil {
			code = envelope.Code
		}
	}
	return nil, upstreamStatus(code, resp.Header.Get("Retry-After"), "SUDA did not return an event stream")
}

func (u upstreamAPI) account(ctx context.Context, token string) (string, *apiProblem) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.infoURL, nil)
	if err != nil {
		return "", problemAt(500, "could not create SUDA account request")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	resp, err := u.client.Do(req)
	if err != nil {
		return "", upstreamFailure(err, "could not verify SUDA account")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", upstreamStatus(resp.StatusCode, resp.Header.Get("Retry-After"), "SUDA account verification failed")
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			ID json.RawMessage `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&envelope); err != nil {
		return "", problemAt(502, "invalid SUDA account response")
	}
	if envelope.Code != 200 {
		return "", upstreamStatus(envelope.Code, resp.Header.Get("Retry-After"), "SUDA account verification failed")
	}
	var identity string
	if err := json.Unmarshal(envelope.Data.ID, &identity); err != nil {
		var number json.Number
		if json.Unmarshal(envelope.Data.ID, &number) == nil {
			identity = number.String()
		}
	}
	if strings.TrimSpace(identity) == "" {
		return "", problemAt(502, "SUDA account response has no account ID")
	}
	return identity, nil
}

var errSUDAContentLimit = errors.New("SUDA content length limit")

func isSUDAContentLimit(message string) bool {
	lower := strings.ToLower(message)
	return strings.Contains(lower, "1406") &&
		(strings.Contains(lower, "data too long for column 'content'") || strings.Contains(lower, `data too long for column "content"`))
}

func contentLimitProblem() *apiProblem {
	return &apiProblem{status: http.StatusBadRequest, code: "context_length_exceeded",
		message: "SUDA chat content exceeds the upstream storage limit. Start a new turn with a shorter prompt, smaller tool output, or a shorter requested reply."}
}

func upstreamFailure(err error, message string) *apiProblem {
	if errors.Is(err, errSUDAContentLimit) {
		return contentLimitProblem()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return problemAt(http.StatusGatewayTimeout, "SUDA request timed out")
	}
	return problemAt(http.StatusBadGateway, message)
}

func upstreamStatus(code int, retryAfter, fallback string) *apiProblem {
	switch code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return problemAt(code, "SUDA rejected the credential")
	case http.StatusTooManyRequests:
		p := problemAt(code, "SUDA rate limit reached")
		p.retryAfter = retryAfter
		return p
	default:
		return problemAt(http.StatusBadGateway, fallback)
	}
}
