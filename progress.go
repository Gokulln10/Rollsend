package main

import (
	"math"
	"sync"
	"time"
)

// The desktop must be able to read progress while the receiver holds its
// filesystem lock to sync a partial file or verify a large video.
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
	BytesPerSecond              float64
	Batch                       *batchProgress `json:",omitempty"`
}

// Measure between confirmed writes. The first upload offset after a check
// is a baseline, since it may include bytes from a previous session.
func (t *transfer) nextSpeed(result reply, now time.Time) float64 {
	if t.Status != "upload" || result.Status != "upload" || result.Offset >= t.Size {
		return 0
	}
	delta := result.Offset - t.Received
	seconds := now.Sub(t.updated).Seconds()
	if delta <= 0 || seconds <= 0 {
		return 0
	}
	rate := float64(delta) / seconds
	if t.BytesPerSecond == 0 {
		return rate
	}
	// Smooth Wi-Fi bursts over about three seconds, independent of how
	// frequently the receiver reports writes or the desktop page refreshes.
	return rate + (t.BytesPerSecond-rate)*math.Exp(-seconds/3)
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
			if result.Status == "preparing" && prev.Status != "paused" && prev.Status != "phoneError" && prev.Status != "corrupt" {
				return
			}
			// A phone-side error notice must not obscure a definitive PC result.
			if (result.Status == "phoneError" || result.Status == "paused") &&
				(prev.Status == "corrupt" || prev.Status == "saved" || prev.Status == "duplicate") {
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
	t.Batch = m.batch
	now := time.Now()
	t.BytesPerSecond = t.nextSpeed(result, now)
	t.Status, t.Path = result.Status, result.Name
	switch t.Status {
	case "upload", "verifying", "saved", "duplicate", "corrupt":
		t.Received = result.Offset
	}
	t.updated = now
	l.recent = append([]transfer{t}, l.recent[:min(5, len(l.recent))]...)
}

func (l *transferLog) snapshot() ([]transfer, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]transfer, len(l.recent))
	copy(out, l.recent)
	for i := range out {
		t := &out[i]
		b := t.Batch
		waitingForNext := i == 0 && b != nil && (t.Status == "saved" || t.Status == "duplicate") &&
			b.Saved+b.Skipped+b.Failed+1 < b.Total
		if t.Status == "upload" || t.Status == "preparing" || waitingForNext {
			t.IdleSeconds = int64(time.Since(t.updated) / time.Second)
		}
	}
	return out, l.version
}
