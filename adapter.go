package main

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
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

func prepareCompletion(request completionRequest) (toolSelection, preparedPrompt, *apiProblem) {
	if request.Model != model {
		return toolSelection{}, preparedPrompt{}, &apiProblem{status: 404, code: "model_not_found", message: "unsupported model"}
	}
	if request.N < 0 || request.N > 1 || len(request.Functions) != 0 ||
		(request.ResponseFormat.Type != "" && request.ResponseFormat.Type != "text") ||
		(len(request.Modalities) != 0 && (len(request.Modalities) != 1 || request.Modalities[0] != "text")) {
		return toolSelection{}, preparedPrompt{}, problemAt(400, "only one completion with text output is supported")
	}
	if err := validateMessages(request.Messages); err != nil {
		return toolSelection{}, preparedPrompt{}, problemAt(400, err.Error())
	}
	tools, err := selectTools(request)
	if err != nil {
		return tools, preparedPrompt{}, problemAt(400, err.Error())
	}
	prompt, err := fitPrompt(request, tools)
	if errors.Is(err, errSUDAContentLimit) {
		return tools, prompt, contentLimitProblem()
	}
	if err != nil {
		return tools, preparedPrompt{}, problemAt(400, err.Error())
	}
	return tools, prompt, nil
}

func collectCompletion(body io.Reader, tools toolSelection, uuid string) (string, []toolCall, *apiProblem) {
	var answer strings.Builder
	err := readEvents(body, func(text string) error {
		answer.WriteString(text)
		return nil
	})
	if err != nil {
		return "", nil, upstreamFailure(err, "invalid or incomplete SUDA event stream")
	}
	if len(tools.names) == 0 {
		return answer.String(), nil, nil
	}
	text, calls, err := tools.parse(answer.String(), uuid)
	if err != nil {
		return "", nil, problemAt(502, err.Error())
	}
	return text, calls, nil
}
