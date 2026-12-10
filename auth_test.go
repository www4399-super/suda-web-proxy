package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestManagedCredentialRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	store, err := openManagedAuth(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("state mode is not 0600: %v", err)
	}
	firstKey := store.state.AgentKey
	upstream := upstreamAPI{chatURL: endpoint, infoURL: profileURL}
	var attempts []string
	upstream.client = &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		key := bearer(r)
		switch r.URL.String() {
		case profileURL:
			account := "1"
			if key == "other-account" {
				account = "2"
			}
			payload := fmt.Sprintf(`{"code":200,"data":{"id":%s}}`, account)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
		case endpoint:
			attempts = append(attempts, key)
			if key != "expired" {
				return mockSSE(t, "rotated"), nil
			}
			// Renewal wins the race before the first upstream response returns.
			if p := store.importToken(r, upstream, "rotated"); p != nil {
				t.Fatalf("rotation failed: %s", p.message)
			}
			body := io.NopCloser(strings.NewReader(`{"code":401}`))
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: body}, nil
		default:
			t.Fatalf("unexpected URL %s", r.URL)
			return nil, nil
		}
	})}
	handler := &gateway{manager: store, upstream: upstream, responses: newResponseStore()}
	update := func(key, token string) *httptest.ResponseRecorder {
		return invoke(handler, "POST", "http://127.0.0.1:8080/auth/token", key, fmt.Sprintf(`{"token":%q}`, token))
	}
	chat := func() *httptest.ResponseRecorder {
		return invoke(handler, "POST", "/v1/chat/completions", firstKey, `{"model":"deepseek-v4-flash","messages":[{"role":"user","content":"hi"}]}`)
	}
	if w := chat(); w.Code != 401 || !strings.Contains(w.Body.String(), "suda_reauth_required") {
		t.Fatalf("no-credential error: %d %s", w.Code, w.Body.String())
	}
	if w := update(firstKey, "expired"); w.Code != 401 {
		t.Fatal("agent key can replace the credential")
	}
	if w := update(store.state.ManagerKey, "expired"); w.Code != 200 {
		t.Fatalf("import: %d %s", w.Code, w.Body.String())
	}
	if w := update(store.state.ManagerKey, "other-account"); w.Code != 409 || store.current() != "expired" {
		t.Fatal("changed to a different account")
	}
	w := chat()
	if w.Code != 200 || !strings.Contains(w.Body.String(), "rotated") ||
		len(attempts) != 2 || attempts[0] != "expired" || attempts[1] != "rotated" {
		t.Fatalf("wrong retry: %d %v", w.Code, attempts)
	}
	reopened, err := openManagedAuth(path)
	if err != nil || reopened.current() != "rotated" || !reopened.allowsAgent(firstKey) {
		t.Fatalf("rotation was not persisted: %v", err)
	}
}

func TestManagementRejectsNonLocalHostAndForeignOrigin(t *testing.T) {
	store, err := openManagedAuth(filepath.Join(t.TempDir(), "auth.json"))
	if err != nil {
		t.Fatal(err)
	}
	g := &gateway{manager: store}
	for _, target := range []string{"http://rebinding.example/auth", "http://127.0.0.1:8080/auth/status"} {
		req := httptest.NewRequest("GET", target, nil)
		req.Header.Set("Origin", "https://other.example")
		req.Header.Set("Authorization", "Bearer "+store.state.ManagerKey)
		w := httptest.NewRecorder()
		g.ServeHTTP(w, req)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatalf("allowed untrusted request: %d", w.Code)
		}
	}
}
