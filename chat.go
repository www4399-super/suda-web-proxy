package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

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
		_ = send(map[string]any{"error": upstreamFailure(err, "incomplete SUDA event stream").body()})
		return
	}
	if err := chunk(map[string]string{}, finish); err == nil {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		_ = controller.Flush()
	}
}

func (g *gateway) complete(w http.ResponseWriter, r *http.Request, cred credential) {
	var request completionRequest
	if problem := decodeRequest(w, r, maxClientRequestSize, &request); problem != nil {
		problem.write(w)
		return
	}
	tools, prompt, problem := prepareCompletion(request)
	g.reportContext(w, prompt)
	if problem != nil {
		problem.write(w)
		return
	}
	uuid, err := newUUID()
	if err != nil {
		problemAt(500, "could not generate request ID").write(w)
		return
	}
	body, problem := g.upstream.openChat(r.Context(), cred, prompt.content, uuid)
	if problem != nil {
		problem.write(w)
		return
	}
	defer body.Close()
	id, created := "chatcmpl-"+uuid, time.Now().Unix()
	if request.Stream && len(tools.names) == 0 {
		streamCompletion(w, body, id, created)
		return
	}
	text, calls, problem := collectCompletion(body, tools, uuid)
	if problem != nil {
		problem.write(w)
		return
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
	writeJSON(w, 200, map[string]any{
		"id": id, "created": created, "model": model, "object": "chat.completion", "usage": nil,
		"choices": []any{map[string]any{"index": 0, "message": output, "finish_reason": finish}},
	})
}
