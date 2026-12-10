package main

import (
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"
)

const upstreamURL = "https://sdai.suda.edu.cn"

func newHandler(upstream *url.URL) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(upstream)
		},
		FlushInterval: -1,
		ModifyResponse: func(response *http.Response) error {
			location, err := url.Parse(response.Header.Get("Location"))
			if err == nil && strings.EqualFold(location.Host, upstream.Host) &&
				(location.Scheme == "" || location.Scheme == upstream.Scheme) {
				// Keep same-site redirects on the proxy and external login redirects intact.
				location.Host = ""
				location.Scheme = ""
				if location.Path == "" {
					location.Path = "/"
				}
				if !strings.HasPrefix(location.EscapedPath(), "//") {
					response.Header.Set("Location", location.String())
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, "无法连接苏大上游服务", http.StatusBadGateway)
		},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && r.URL.Path == "/" && r.URL.RawQuery == "" {
			http.Redirect(w, r, "/chat?modelId=10", http.StatusFound)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

func main() {
	upstream, err := url.Parse(upstreamURL)
	if err != nil {
		log.Fatal(err)
	}

	server := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           newHandler(upstream),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	log.Printf("http://%s → %s", server.Addr, upstream)
	log.Fatal(server.ListenAndServe())
}
