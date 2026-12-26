package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// sharedMemory is the local hub every paired assistant reads and writes
// through action collab_memory_read / collab_memory_write, so Muse, Dot
// and the desktop share one memory list. It is plain local JSON; secrets
// must not be written here (the pairing prompt says so, and entries are
// visible to every bound assistant).
type sharedMemory struct {
	path string
	mu   sync.Mutex
}

type memoryEntry struct {
	ID   int       `json:"id"`
	Text string    `json:"text"`
	From string    `json:"from"`
	At   time.Time `json:"at"`
}

const (
	memoryEntryLimit = 500
	memoryTextLimit  = 4000
)

func (m *sharedMemory) load() ([]memoryEntry, error) {
	b, e := os.ReadFile(m.path)
	if errors.Is(e, os.ErrNotExist) {
		return []memoryEntry{}, nil
	}
	if e != nil || len(b) > 4<<20 {
		return nil, errors.New("shared memory unavailable")
	}
	var all []memoryEntry
	if json.Unmarshal(b, &all) != nil || all == nil {
		return nil, errors.New("shared memory unavailable")
	}
	return all, nil
}

func (m *sharedMemory) save(all []memoryEntry) error {
	b, e := json.Marshal(all)
	if e != nil {
		return e
	}
	dir := filepath.Dir(m.path)
	if e = os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".memory-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	return os.Rename(f.Name(), m.path)
}

func (m *sharedMemory) list() ([]memoryEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.load()
}

func (m *sharedMemory) write(from, text string) (memoryEntry, bool, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > memoryTextLimit || !utf8.ValidString(text) {
		return memoryEntry{}, false, errors.New("memory text must be 1-4000 characters")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, e := m.load()
	if e != nil {
		return memoryEntry{}, false, e
	}
	for _, entry := range all {
		if entry.Text == text {
			return entry, true, nil
		}
	}
	if len(all) >= memoryEntryLimit {
		return memoryEntry{}, false, errors.New("shared memory is full (500 entries)")
	}
	entry := memoryEntry{ID: len(all) + 1, Text: text, From: from, At: time.Now().UTC()}
	if e = m.save(append(all, entry)); e != nil {
		return memoryEntry{}, false, e
	}
	return entry, false, nil
}
