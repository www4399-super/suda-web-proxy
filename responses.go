package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type responseRequest struct {
	Model         string            `json:"model"`
	Input         json.RawMessage   `json:"input"`
	Instructions  string            `json:"instructions"`
	PreviousID    string            `json:"previous_response_id"`
	Stream        bool              `json:"stream"`
	Store         *bool             `json:"store"`
	ParallelTools *bool             `json:"parallel_tool_calls"`
	Tools         []json.RawMessage `json:"tools"`
	ToolChoice    json.RawMessage   `json:"tool_choice"`
	Background    bool              `json:"background"`
	Conversation  json.RawMessage   `json:"conversation"`
	Include       []string          `json:"include"`
	Text          struct {
		Format struct {
			Type string `json:"type"`
		} `json:"format"`
	} `json:"text"`
}

type responseInputItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Output    json.RawMessage `json:"output"`
}

func responseText(raw json.RawMessage) (string, error) {
	var text string
	if len(raw) != 0 && raw[0] == '"' && json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	var parts []struct {
		Type string  `json:"type"`
		Text *string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil || len(parts) == 0 {
		return "", errors.New("input must contain text")
	}
	var out strings.Builder
	for _, part := range parts {
		if part.Text == nil || (part.Type != "input_text" && part.Type != "output_text") {
			return "", errors.New("only input_text and output_text content parts are supported")
		}
		out.WriteString(*part.Text)
	}
	return out.String(), nil
}

func responseMessages(raw json.RawMessage) ([]message, error) {
	if len(raw) != 0 && raw[0] == '"' {
		var text string
		err := json.Unmarshal(raw, &text)
		return []message{{Role: "user", Content: text}}, err
	}
	var items []responseInputItem
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, errors.New("input must be a string or a non-empty array of items")
	}
	messages := make([]message, 0, len(items))
	for _, item := range items {
		switch item.Type {
		case "", "message":
			text, err := responseText(item.Content)
			if err != nil {
				return nil, err
			}
			if item.Role == "tool" {
				return nil, errors.New("use a function_call_output item for tool results")
			}
			messages = append(messages, message{Role: item.Role, Content: text})
		case "function_call":
			var args map[string]json.RawMessage
			if item.CallID == "" || !validToolName.MatchString(item.Name) ||
				json.Unmarshal([]byte(item.Arguments), &args) != nil || args == nil {
				return nil, errors.New("invalid function_call item")
			}
			call := toolCall{ID: item.CallID, Type: "function"}
			call.Function.Name, call.Function.Arguments = item.Name, item.Arguments
			messages = append(messages, message{Role: "assistant", ToolCalls: []toolCall{call}})
		case "function_call_output":
			text, err := responseText(item.Output)
			if err != nil || item.CallID == "" {
				return nil, errors.New("function_call_output requires call_id and text output")
			}
			messages = append(messages, message{Role: "tool", Content: text, ToolCallID: item.CallID})
		default:
			return nil, errors.New("unsupported Responses input item")
		}
	}
	return messages, nil
}

func responseTools(in []json.RawMessage) ([]functionTool, error) {
	tools := make([]functionTool, 0, len(in))
	for _, raw := range in {
		var flat struct {
			Type        string          `json:"type"`
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
			Strict      *bool           `json:"strict"`
		}
		if err := json.Unmarshal(raw, &flat); err != nil || flat.Type != "function" {
			return nil, errors.New("only function tools are supported")
		}
		var tool functionTool
		tool.Type = flat.Type
		tool.Function.Name, tool.Function.Description, tool.Function.Parameters, tool.Function.Strict = flat.Name, flat.Description, flat.Parameters, flat.Strict
		tools = append(tools, tool)
	}
	return tools, nil
}

func (g *gateway) responseCompletion(input responseRequest, owner [32]byte) (completionRequest, *apiProblem) {
	out := completionRequest{Model: input.Model, Stream: input.Stream, ParallelTools: input.ParallelTools}
	if input.Background || (len(input.Conversation) != 0 && string(input.Conversation) != "null") ||
		len(input.Include) != 0 || (input.Text.Format.Type != "" && input.Text.Format.Type != "text") {
		return out, problemAt(400, "only foreground text Responses are supported")
	}
	messages, err := responseMessages(input.Input)
	if err != nil {
		return out, problemAt(400, err.Error())
	}
	if input.PreviousID != "" {
		prior, ok := g.responses.load(input.PreviousID, owner)
		if !ok {
			return out, &apiProblem{status: 404, code: "response_not_found", message: "previous response is unavailable or expired"}
		}
		messages = append(prior, messages...)
	}
	if input.Instructions != "" {
		messages = append([]message{{Role: "developer", Content: input.Instructions}}, messages...)
	}
	pending := make(map[string]bool)
	for _, msg := range messages {
		for _, call := range msg.ToolCalls {
			pending[call.ID] = true
		}
		if msg.Role == "tool" {
			if !pending[msg.ToolCallID] {
				return out, problemAt(400, "function_call_output must match an earlier function_call")
			}
			delete(pending, msg.ToolCallID)
		}
	}
	out.Messages = messages
	out.Tools, err = responseTools(input.Tools)
	if err != nil {
		return out, problemAt(400, err.Error())
	}
	out.ToolChoice = input.ToolChoice
	if len(input.ToolChoice) > 0 && input.ToolChoice[0] == '{' {
		var flat struct {
			Type string `json:"type"`
			Name string `json:"name"`
		}
		if err := json.Unmarshal(input.ToolChoice, &flat); err != nil || flat.Type != "function" {
			return out, problemAt(400, "tool_choice must select a declared function")
		}
		out.ToolChoice, _ = json.Marshal(map[string]any{"type": "function", "function": map[string]string{"name": flat.Name}})
	}
	return out, nil
}

type responseObject struct {
	ID           string            `json:"id"`
	Object       string            `json:"object"`
	CreatedAt    int64             `json:"created_at"`
	Status       string            `json:"status"`
	Model        string            `json:"model"`
	Output       []map[string]any  `json:"output"`
	Usage        any               `json:"usage"`
	Error        any               `json:"error"`
	Incomplete   any               `json:"incomplete_details"`
	Instructions any               `json:"instructions"`
	PreviousID   any               `json:"previous_response_id"`
	Parallel     bool              `json:"parallel_tool_calls"`
	Tools        []json.RawMessage `json:"tools"`
	ToolChoice   json.RawMessage   `json:"tool_choice"`
	Store        bool              `json:"store"`
}

func textPart(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text, "annotations": []any{}, "logprobs": []any{}}
}

func responseMessage(id, status, text string) map[string]any {
	return map[string]any{"id": id, "type": "message", "role": "assistant", "status": status, "content": []any{textPart(text)}}
}

func responseFunction(id, status, arguments string, call toolCall) map[string]any {
	return map[string]any{"id": id, "type": "function_call", "status": status, "call_id": call.ID,
		"name": call.Function.Name, "arguments": arguments}
}

func (g *gateway) respond(w http.ResponseWriter, r *http.Request, cred credential) {
	var input responseRequest
	if p := decodeRequest(w, r, maxClientRequestSize, &input); p != nil {
		p.write(w)
		return
	}
	request, p := g.responseCompletion(input, cred.scope)
	if p != nil {
		p.write(w)
		return
	}
	tools, prompt, p := prepareCompletion(request)
	g.reportContext(w, prompt)
	if p != nil {
		p.write(w)
		return
	}
	uuid, err := newUUID()
	if err != nil {
		problemAt(500, "could not generate request ID").write(w)
		return
	}
	body, p := g.upstream.openChat(r.Context(), cred, prompt.content, uuid)
	if p != nil {
		p.write(w)
		return
	}
	defer body.Close()
	result := responseObject{
		ID: "resp_" + uuid, Object: "response", CreatedAt: time.Now().Unix(), Status: "in_progress", Model: model,
		Output: []map[string]any{}, Parallel: tools.parallel, Store: input.Store == nil || *input.Store,
		Tools: input.Tools, ToolChoice: input.ToolChoice,
	}
	if input.PreviousID != "" {
		result.PreviousID = input.PreviousID
	}
	if input.Instructions != "" {
		result.Instructions = input.Instructions
	}
	if result.Tools == nil {
		result.Tools = []json.RawMessage{}
	}
	if len(result.ToolChoice) == 0 || string(result.ToolChoice) == "null" {
		result.ToolChoice = json.RawMessage(`"auto"`)
	}
	remember := func(text string, calls []toolCall) {
		if result.Store {
			history := request.Messages
			// Instructions are request-scoped; developer messages inside input are history.
			if input.Instructions != "" {
				history = history[1:]
			}
			history = append(history, message{Role: "assistant", Content: text, ToolCalls: calls})
			g.responses.remember(result.ID, cred.scope, history)
		}
	}
	if request.Stream && len(tools.names) == 0 {
		streamResponse(w, body, uuid, result, remember)
		return
	}
	text, calls, p := collectCompletion(body, tools, uuid)
	if p != nil {
		p.write(w)
		return
	}
	remember(text, calls)
	if request.Stream {
		streamBufferedResponse(w, uuid, result, text, calls)
		return
	}
	result.Status = "completed"
	if len(calls) == 0 {
		result.Output = append(result.Output, responseMessage("msg_"+uuid, "completed", text))
	}
	for i, call := range calls {
		result.Output = append(result.Output, responseFunction(fmt.Sprintf("fc_%s_%d", uuid, i), "completed", call.Function.Arguments, call))
	}
	writeJSON(w, 200, result)
}

type responseEvents struct {
	w   http.ResponseWriter
	seq int
	err error
}

func startResponseEvents(w http.ResponseWriter, result responseObject) *responseEvents {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	events := &responseEvents{w: w}
	events.send("response.created", map[string]any{"response": result})
	events.send("response.in_progress", map[string]any{"response": result})
	return events
}

func (s *responseEvents) send(kind string, fields map[string]any) {
	if s.err != nil {
		return
	}
	fields["type"], fields["sequence_number"] = kind, s.seq
	s.seq++
	data, err := json.Marshal(fields)
	if err == nil {
		_, err = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", kind, data)
	}
	if err == nil {
		err = http.NewResponseController(s.w).Flush()
	}
	s.err = err
}

func (s *responseEvents) startText(id string) {
	item := map[string]any{"type": "message", "id": id, "role": "assistant", "status": "in_progress", "content": []any{}}
	s.send("response.output_item.added", map[string]any{"output_index": 0, "item": item})
	s.send("response.content_part.added", map[string]any{"item_id": id, "output_index": 0, "content_index": 0, "part": textPart("")})
}

func (s *responseEvents) textDelta(id, text string) {
	if text != "" {
		s.send("response.output_text.delta", map[string]any{"item_id": id, "output_index": 0, "content_index": 0, "delta": text, "logprobs": []any{}})
	}
}

func (s *responseEvents) finishText(result responseObject, id, text string) {
	s.send("response.output_text.done", map[string]any{"item_id": id, "output_index": 0, "content_index": 0, "text": text, "logprobs": []any{}})
	s.send("response.content_part.done", map[string]any{"item_id": id, "output_index": 0, "content_index": 0, "part": textPart(text)})
	item := responseMessage(id, "completed", text)
	s.send("response.output_item.done", map[string]any{"output_index": 0, "item": item})
	result.Output, result.Status = append(result.Output, item), "completed"
	s.send("response.completed", map[string]any{"response": result})
}

func streamResponse(w http.ResponseWriter, body io.Reader, uuid string, result responseObject, remember func(string, []toolCall)) {
	events := startResponseEvents(w, result)
	id := "msg_" + uuid
	events.startText(id)
	var text strings.Builder
	if err := readEvents(body, func(delta string) error {
		text.WriteString(delta)
		events.textDelta(id, delta)
		return events.err
	}); err != nil {
		p := upstreamFailure(err, "invalid or incomplete SUDA event stream")
		result.Status = "failed"
		code := p.code
		if code == "" {
			code = "server_error"
		}
		result.Error = map[string]string{"code": code, "message": p.message}
		events.send("response.failed", map[string]any{"response": result})
		return
	}
	remember(text.String(), nil)
	events.finishText(result, id, text.String())
}

func streamBufferedResponse(w http.ResponseWriter, uuid string, result responseObject, text string, calls []toolCall) {
	events := startResponseEvents(w, result)
	if len(calls) == 0 {
		id := "msg_" + uuid
		events.startText(id)
		events.textDelta(id, text)
		events.finishText(result, id, text)
		return
	}
	for i, call := range calls {
		id := fmt.Sprintf("fc_%s_%d", uuid, i)
		events.send("response.output_item.added", map[string]any{"output_index": i, "item": responseFunction(id, "in_progress", "", call)})
		events.send("response.function_call_arguments.delta", map[string]any{"item_id": id, "output_index": i, "delta": call.Function.Arguments})
		events.send("response.function_call_arguments.done", map[string]any{"item_id": id, "output_index": i, "name": call.Function.Name, "arguments": call.Function.Arguments})
		item := responseFunction(id, "completed", call.Function.Arguments, call)
		events.send("response.output_item.done", map[string]any{"output_index": i, "item": item})
		result.Output = append(result.Output, item)
	}
	result.Status = "completed"
	events.send("response.completed", map[string]any{"response": result})
}
