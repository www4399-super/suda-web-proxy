package main

import (
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestHomeRedirect(t *testing.T) {
	upstream, err := url.Parse(upstreamURL)
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	newHandler(upstream).ServeHTTP(recorder, httptest.NewRequest("GET", "/", nil))
	if recorder.Code != 302 || recorder.Header().Get("Location") != "/chat?modelId=10" {
		t.Fatalf("unexpected redirect: %d %s", recorder.Code, recorder.Header().Get("Location"))
	}
}
