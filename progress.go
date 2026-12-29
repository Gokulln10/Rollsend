package main

import (
	"sync"
	"time"
)

// The desktop must be able to read progress while the receiver holds its
// filesystem lock to sync a chunk or verify a large video.
type transferLog struct {
	mu      sync.Mutex
	version string
	recent  []transfer
}

type transfer struct {
	key                         string
	updated                     time.Time
	Name, Status, Path          string
	Size, Received, IdleSeconds int64
}

func (l *transferLog) reset(version string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.version = version
	l.recent = nil
}

// Keep just the latest few files in memory, most recent activity first.
// Only report bytes from a successful disk write or the receiver's resume check.
func (l *transferLog) update(key string, m media, result reply) {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := transfer{key: key, Name: m.Name, Size: m.Size}
	for i, prev := range l.recent {
		if prev.key == key && prev.Size == m.Size {
			// The optional preparation notice may arrive after the first check.
			if result.Status == "preparing" {
				return
			}
			t = prev
			l.recent = append(l.recent[:i], l.recent[i+1:]...)
			break
		}
	}
	if m.Name != "" {
		t.Name = m.Name
	}
	t.Status, t.Path = result.Status, result.Name
	switch t.Status {
	case "upload", "verifying", "saved", "duplicate", "corrupt":
		t.Received = result.Offset
	}
	t.updated = time.Now()
	l.recent = append([]transfer{t}, l.recent[:min(5, len(l.recent))]...)
}

func (l *transferLog) snapshot() ([]transfer, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]transfer, len(l.recent))
	copy(out, l.recent)
	for i := range out {
		if out[i].Status == "upload" || out[i].Status == "preparing" {
			out[i].IdleSeconds = int64(time.Since(out[i].updated) / time.Second)
		}
	}
	return out, l.version
}
