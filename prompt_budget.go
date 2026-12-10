package main

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"unicode/utf8"
)

// This content size has been verified against the live SUDA chat endpoint.
// The database column's exact capacity is not published.
const (
	sudaContentBudget    = 48 * 1024
	maxClientRequestSize = 8 * 1024 * 1024
)

type contextSize struct {
	original int
	sent     int
}

func (g *gateway) reportContext(w http.ResponseWriter, p preparedPrompt) {
	p.writeHeaders(w)
	if p.originalBytes > 0 {
		g.contextSize.Store(&contextSize{original: p.originalBytes, sent: len(p.content)})
	}
}

type preparedPrompt struct {
	content       string
	originalBytes int
}

func (p preparedPrompt) writeHeaders(w http.ResponseWriter) {
	w.Header().Set("X-SUDA-Context-Budget", strconv.Itoa(sudaContentBudget))
	if p.originalBytes == 0 {
		return
	}
	w.Header().Set("X-SUDA-Context-Original-Bytes", strconv.Itoa(p.originalBytes))
	if p.content == "" {
		return
	}
	w.Header().Set("X-SUDA-Context-Bytes", strconv.Itoa(len(p.content)))
	if len(p.content) < p.originalBytes {
		w.Header().Set("X-SUDA-Context-Trimmed", "true")
	}
}

func fitPrompt(request completionRequest, tools toolSelection) (preparedPrompt, error) {
	full, err := tools.prompt(request)
	result := preparedPrompt{content: full, originalBytes: len(full)}
	if err != nil || len(full) <= sudaContentBudget {
		return result, err
	}

	// Presentation text can be shortened without changing the function name,
	// parameters, or the schema used to validate the returned arguments.
	if len(tools.names) != 0 {
		request.Tools = slices.Clone(request.Tools)
		for i := range request.Tools {
			f := &request.Tools[i].Function
			f.Description = shortenText(f.Description, 768, "…", false)
		}
		if text, err := tools.prompt(request); err != nil || len(text) <= sudaContentBudget {
			result.content = text
			return result, err
		}
	}

	all := request.Messages
	turns := safeTurnBoundaries(all)
	retain := func(start int) []message {
		kept := make([]message, 0, len(all)-start)
		for _, msg := range all[:start] {
			if msg.Role == "system" || msg.Role == "developer" {
				kept = append(kept, msg)
			}
		}
		return append(kept, all[start:]...)
	}

	index := sort.Search(len(turns), func(i int) bool {
		request.Messages = retain(turns[i])
		result.content, err = tools.prompt(request)
		return err != nil || len(result.content) <= sudaContentBudget
	})
	if err != nil {
		return result, err
	}
	if index < len(turns) {
		request.Messages = retain(turns[index])
		result.content, err = tools.prompt(request)
		return result, err
	}

	// Keep the current turn intact, including matching tool call IDs. Only
	// shorten large tool results when even the newest turn cannot fit.
	request.Messages = retain(turns[len(turns)-1])
	for _, maxResult := range []int{8 * 1024, 2 * 1024} {
		for i := range request.Messages {
			msg := &request.Messages[i]
			if msg.Role == "tool" {
				msg.Content = shortenText(msg.Content, maxResult, "\n[Tool output shortened by the SUDA proxy]\n", true)
			}
		}
		result.content, err = tools.prompt(request)
		if err != nil || len(result.content) <= sudaContentBudget {
			return result, err
		}
	}
	result.content = ""
	return result, errSUDAContentLimit
}

func safeTurnBoundaries(messages []message) []int {
	calls := make(map[string]int)
	crossings := make([]int, len(messages)+1)
	for i, msg := range messages {
		for _, call := range msg.ToolCalls {
			calls[call.ID] = i
		}
		if msg.Role == "tool" {
			if start, ok := calls[msg.ToolCallID]; ok {
				crossings[start+1]++
				crossings[i+1]--
			}
		}
	}
	result := []int{0}
	blocked := 0
	for i, msg := range messages {
		blocked += crossings[i]
		if i > 0 && blocked == 0 && msg.Role == "user" {
			result = append(result, i)
		}
	}
	return result
}

func shortenText(value string, limit int, marker string, keepTail bool) string {
	if len(value) <= limit {
		return value
	}
	budget := limit - len(marker)
	head, tail := budget, len(value)
	if keepTail {
		head = budget * 3 / 4
		tail = len(value) - (budget - head)
	}
	for head > 0 && !utf8.RuneStart(value[head]) {
		head--
	}
	for tail < len(value) && !utf8.RuneStart(value[tail]) {
		tail++
	}
	return value[:head] + marker + value[tail:]
}
