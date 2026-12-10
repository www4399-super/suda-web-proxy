package main

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

//go:embed templates/auth.html
var authPage []byte

//go:embed templates/auth.js
var authScript []byte

type authState struct {
	AgentKey   string `json:"agent_key"`
	ManagerKey string `json:"manager_key"`
	Token      string `json:"suda_token,omitempty"`
	Account    string `json:"account_digest,omitempty"`
}

type managedAuth struct {
	mu      sync.RWMutex
	state   authState
	path    string
	version uint64
}

func openManagedAuth(path string) (*managedAuth, error) {
	store := &managedAuth{path: path}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
		agent, err := newSecret("suda-local-")
		if err != nil {
			return nil, err
		}
		manager, err := newSecret("suda-manage-")
		if err != nil {
			return nil, err
		}
		store.state = authState{AgentKey: agent, ManagerKey: manager}
		if err := store.save(store.state, true); err != nil {
			if errors.Is(err, os.ErrExist) {
				return openManagedAuth(path)
			}
			return nil, err
		}
		return store, nil
	case err != nil:
		return nil, err
	}
	if !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) || info.Size() > 16*1024 {
		return nil, errors.New("managed state must be a private regular file, mode 0600")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(data, &store.state) != nil || !strings.HasPrefix(store.state.AgentKey, "suda-local-") ||
		!strings.HasPrefix(store.state.ManagerKey, "suda-manage-") || (store.state.Token == "") != (store.state.Account == "") {
		return nil, errors.New("invalid managed state")
	}
	return store, nil
}

func (m *managedAuth) save(state authState, initial bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(m.path), ".suda-state-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	err = json.NewEncoder(tmp).Encode(state)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if initial {
		return os.Link(tmp.Name(), m.path)
	}
	return os.Rename(tmp.Name(), m.path)
}

func (m *managedAuth) current() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state.Token
}

func (m *managedAuth) allowsAgent(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return subtle.ConstantTimeCompare([]byte(m.state.AgentKey), []byte(key)) == 1
}

func (m *managedAuth) allowsManager(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return subtle.ConstantTimeCompare([]byte(m.state.ManagerKey), []byte(key)) == 1
}

func (m *managedAuth) importToken(r *http.Request, u upstreamAPI, token string) *apiProblem {
	m.mu.RLock()
	version := m.version
	m.mu.RUnlock()
	account, problem := u.account(r.Context(), token)
	if problem != nil {
		return problem
	}
	digest := sha256.Sum256([]byte(account))
	binding := hex.EncodeToString(digest[:])
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.Account != "" && m.state.Account != binding {
		return &apiProblem{status: 409, code: "suda_account_mismatch", message: "The credential belongs to a different SUDA account"}
	}
	if m.state.Token == token {
		return nil
	}
	if version != m.version {
		return problemAt(409, "credential changed while this update was being verified")
	}
	next := m.state
	next.Account, next.Token = binding, token
	if err := m.save(next, false); err != nil {
		return problemAt(500, "could not save the SUDA credential")
	}
	m.state = next
	m.version++
	return nil
}

func localHost(hostPort string) bool {
	host := hostPort
	if h, _, err := net.SplitHostPort(hostPort); err == nil {
		host = h
	}
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || host == "[::1]"
}

func extensionOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "chrome-extension" && u.User == nil && len(u.Host) == 32 &&
		strings.Trim(u.Host, "abcdefghijklmnop") == "" && u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func (g *gateway) serveAuth(w http.ResponseWriter, r *http.Request) {
	if !localHost(r.Host) {
		problemAt(403, "management requires a loopback Host").write(w)
		return
	}
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	switch r.URL.Path {
	case "/auth", "/auth/ui.js":
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			problemAt(405, "method not allowed").write(w)
			return
		}
		if r.URL.Path == "/auth" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(authPage)
		} else {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			_, _ = w.Write(authScript)
		}
	case "/auth/status", "/auth/token":
		origin := r.Header.Get("Origin")
		extension := extensionOrigin(origin)
		if origin != "" && origin != "http://"+r.Host && !extension {
			problemAt(403, "management origin is not allowed").write(w)
			return
		}
		if extension {
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Origin", origin)
			if r.Method == http.MethodOptions {
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.WriteHeader(204)
				return
			}
		}
		key := bearer(r)
		if key == "" || !g.manager.allowsManager(key) {
			problemAt(401, "a valid management key is required").write(w)
			return
		}
		method := http.MethodGet
		if r.URL.Path == "/auth/token" {
			method = http.MethodPost
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			problemAt(405, "method not allowed").write(w)
			return
		}
		if method == http.MethodGet {
			writeJSON(w, 200, map[string]any{"configured": g.manager.current() != ""})
			return
		}
		var input struct {
			Token string `json:"token"`
		}
		if p := decodeRequest(w, r, 12*1024, &input); p != nil {
			p.write(w)
			return
		}
		input.Token = strings.TrimSpace(input.Token)
		if input.Token == "" || len(input.Token) > 8192 || strings.IndexFunc(input.Token, func(r rune) bool { return r <= 32 || r >= 127 }) != -1 {
			problemAt(400, "enter a SUDA Bearer credential without its prefix").write(w)
			return
		}
		if p := g.manager.importToken(r, g.upstream, input.Token); p != nil {
			p.write(w)
			return
		}
		writeJSON(w, 200, map[string]any{"configured": true})
	default:
		problemAt(404, "unknown endpoint").write(w)
	}
}

func (m *managedAuth) showKeys() {
	m.mu.RLock()
	defer m.mu.RUnlock()
	fmt.Printf("Agent API Key: %s\nManagement Key: %s\n", m.state.AgentKey, m.state.ManagerKey)
}
