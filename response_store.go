package main

import (
	"encoding/json"
	"sync"
	"time"
)

const (
	responseTTL      = 30 * time.Minute
	maxResponseCount = 64
	maxStoredHistory = 1024 * 1024
)

type responseHistory struct {
	owner   [32]byte
	data    []byte
	expires time.Time
}

type responseStore struct {
	mu      sync.Mutex
	entries map[string]responseHistory
	now     func() time.Time
}

func newResponseStore() *responseStore {
	return &responseStore{entries: make(map[string]responseHistory), now: time.Now}
}

func (s *responseStore) load(id string, owner [32]byte) ([]message, bool) {
	s.mu.Lock()
	entry, ok := s.entries[id]
	if ok && !entry.expires.After(s.now()) {
		delete(s.entries, id)
		ok = false
	}
	s.mu.Unlock()
	if !ok || entry.owner != owner {
		return nil, false
	}
	var history []message
	err := json.Unmarshal(entry.data, &history)
	return history, err == nil
}

func (s *responseStore) remember(id string, owner [32]byte, history []message) {
	data, err := json.Marshal(history)
	if err != nil || len(data) > maxStoredHistory {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	oldestID := ""
	var oldest time.Time
	for key, entry := range s.entries {
		if !entry.expires.After(now) {
			delete(s.entries, key)
		} else if oldestID == "" || entry.expires.Before(oldest) {
			oldestID, oldest = key, entry.expires
		}
	}
	if len(s.entries) >= maxResponseCount {
		delete(s.entries, oldestID)
	}
	s.entries[id] = responseHistory{owner: owner, data: data, expires: now.Add(responseTTL)}
}
