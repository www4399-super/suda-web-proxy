package main

import (
	"net/http"
	"time"
)

func localServer(address string, handler http.Handler, timeout time.Duration) *http.Server {
	return &http.Server{
		Addr: address, Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 90 * time.Second, WriteTimeout: timeout + 35*time.Second,
	}
}
