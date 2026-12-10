package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"
)

func main() {
	port := flag.Int("port", 8080, "local port on 127.0.0.1")
	statePath := flag.String("managed-state", "", "private state file for local keys and SUDA credential")
	showKeys := flag.Bool("show-keys", false, "print local keys to the terminal and exit")
	timeout := flag.Duration("upstream-timeout", 5*time.Minute, "overall timeout per upstream request")
	flag.Parse()
	if *port < 1 || *port > 65535 || *timeout <= 0 {
		log.Fatal("port must be between 1 and 65535 and upstream timeout must be positive")
	}
	handler := newHandler(upstreamClient(*timeout), endpoint)
	if *statePath != "" {
		manager, err := openManagedAuth(*statePath)
		if err != nil {
			log.Fatal(err)
		}
		if *showKeys {
			manager.showKeys()
			return
		}
		handler.manager = manager
	} else if *showKeys {
		log.Fatal("-show-keys requires -managed-state")
	}
	server := &http.Server{
		Addr: fmt.Sprintf("127.0.0.1:%d", *port), Handler: handler,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		IdleTimeout: 90 * time.Second, WriteTimeout: *timeout + 35*time.Second,
	}
	log.Printf("SUDA OpenAI gateway: http://%s/v1", server.Addr)
	log.Fatal(server.ListenAndServe())
}
