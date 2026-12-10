package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

const model = "deepseek-v4-flash"

type apiProblem struct {
	status     int
	code       string
	message    string
	retryAfter string
}

func problemAt(status int, message string) *apiProblem {
	return &apiProblem{status: status, message: message}
}

func reauthProblem() *apiProblem {
	return &apiProblem{status: 401, code: "suda_reauth_required", message: "Update the SUDA credential at the local /auth page"}
}

func (p *apiProblem) body() map[string]any {
	kind := "invalid_request_error"
	switch {
	case p.status == 401 || p.status == 403:
		kind = "authentication_error"
	case p.status == 429:
		kind = "rate_limit_error"
	case p.status >= 500:
		kind = "server_error"
	}
	var code any
	if p.code != "" {
		code = p.code
	}
	return map[string]any{"message": p.message, "type": kind, "code": code, "param": nil}
}

func (p *apiProblem) write(w http.ResponseWriter) {
	if p.retryAfter != "" {
		w.Header().Set("Retry-After", p.retryAfter)
	}
	if p.status == 401 {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	writeJSON(w, p.status, map[string]any{"error": p.body()})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodeRequest(w http.ResponseWriter, r *http.Request, maxBytes int64, value any) *apiProblem {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	err := decoder.Decode(value)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			return nil
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return problemAt(413, "request body exceeds the size limit")
	}
	return problemAt(400, "invalid JSON request")
}

func bearer(r *http.Request) string {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	auth := strings.Fields(values[0])
	if len(auth) != 2 || !strings.EqualFold(auth[0], "Bearer") {
		return ""
	}
	return auth[1]
}

type credential struct {
	token   string
	scope   [32]byte
	manager *managedAuth
}

type gateway struct {
	upstream    upstreamAPI
	manager     *managedAuth
	responses   *responseStore
	contextSize atomic.Pointer[contextSize]
}

func newHandler(client *http.Client, upstream string) *gateway {
	return &gateway{upstream: upstreamAPI{client: client, chatURL: upstream, infoURL: profileURL}, responses: newResponseStore()}
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if strings.HasPrefix(r.URL.Path, "/auth") && g.manager != nil {
		g.serveAuth(w, r)
		return
	}
	path := r.URL.Path
	method := http.MethodGet
	switch {
	case path == "/v1/chat/completions", path == "/v1/responses":
		method = http.MethodPost
	case path == "/healthz", path == "/v1/models", strings.HasPrefix(path, "/v1/models/"):
	default:
		problemAt(404, "unknown endpoint").write(w)
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		problemAt(405, "method not allowed").write(w)
		return
	}
	if path == "/healthz" {
		writeJSON(w, 200, map[string]string{"status": "ok"})
		return
	}
	key := bearer(r)
	if key == "" || (g.manager != nil && !g.manager.allowsAgent(key)) {
		problemAt(401, "a valid API key is required").write(w)
		return
	}
	cred := credential{token: key, scope: sha256.Sum256([]byte(key)), manager: g.manager}
	if g.manager != nil {
		cred.token = g.manager.current()
	}
	modelInfo := map[string]any{"id": model, "object": "model", "created": 0, "owned_by": "suda"}
	switch path {
	case "/v1/models":
		writeJSON(w, 200, map[string]any{"object": "list", "data": []any{modelInfo}})
	case "/v1/models/" + model:
		writeJSON(w, 200, modelInfo)
	case "/v1/chat/completions":
		g.complete(w, r, cred)
	case "/v1/responses":
		g.respond(w, r, cred)
	default:
		(&apiProblem{status: 404, code: "model_not_found", message: "model not found"}).write(w)
	}
}
