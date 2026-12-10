//go:build !desktop

package main

import (
	"flag"
	"fmt"
	"log"
	"time"
)

func main() {
	port := flag.Int("port", 8080, "local port on 127.0.0.1")
	statePath := flag.String("managed-state", "", "private state file for local keys and SUDA credential")
	showKeys := flag.Bool("show-keys", false, "print local keys to the terminal and exit")
	timeout := flag.Duration("upstream-timeout", 5*time.Minute, "overall timeout per upstream request")
	version := flag.Bool("version", false, "print version and exit")
	flag.Parse()
	if *version {
		fmt.Println(releaseVersion)
		return
	}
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
	server := localServer(fmt.Sprintf("127.0.0.1:%d", *port), handler, *timeout)
	log.Printf("SUDA OpenAI gateway: http://%s/v1", server.Addr)
	log.Fatal(server.ListenAndServe())
}
