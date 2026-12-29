package main

import (
	"encoding/json"
	"net/http"
)

// The sender knows the selection and previous results. The PC supplies the
// current file's offset and outcome. This metadata is only used for display.
type batchProgress struct {
	ID                            string
	Slot                          int
	Total, Saved, Skipped, Failed int64
	Size, Confirmed, Rate         int64
}

func (b batchProgress) priorFiles() int64 {
	return b.Saved + b.Skipped + b.Failed
}

func readBatch(r *http.Request, size int64) *batchProgress {
	return parseBatch(r.Header.Get("X-Rollsend-Batch"), size)
}

func parseBatch(value string, size int64) *batchProgress {
	var b batchProgress
	const maxSafe = 1<<53 - 1 // largest exact integer in the browser
	if value == "" || len(value) > 512 || json.Unmarshal([]byte(value), &b) != nil ||
		len(b.ID) > 48 || b.Slot < 0 || b.Slot > 1 || b.Slot == 1 && b.ID == "" ||
		b.Total < 2 || b.Total > 1<<31 || b.Size < size || b.Size > maxSafe ||
		b.Confirmed < 0 || b.Confirmed > b.Size-size || b.Rate < 0 || b.Rate > maxSafe ||
		min(b.Saved, b.Skipped, b.Failed) < 0 || max(b.Saved, b.Skipped, b.Failed) >= b.Total ||
		b.priorFiles() >= b.Total {
		return nil
	}
	return &b
}

// Report a manual pause or a file that the phone could not send. The normal
// transfer path never depends on this optional notification.
func (s *receiver) batchNotice(w http.ResponseWriter, r *http.Request) {
	var note struct {
		media
		Paused bool
	}
	key := r.Header.Get("X-Rollsend-Transfer")
	if key == "" || len(key) > 48 || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&note) != nil ||
		note.Size < 0 || note.Size > 1<<40 {
		http.Error(w, "Invalid batch notice", 400)
		return
	}
	note.batch = readBatch(r, note.Size)
	if note.batch == nil && (!note.Paused || r.Header.Get("X-Rollsend-Batch") != "") {
		http.Error(w, "Invalid batch totals", 400)
		return
	}
	if !safe(note.Name) {
		note.Name = "File on phone"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folder == "" || r.Header.Get("X-Rollsend-Destination") != s.version {
		http.Error(w, "The PC save folder changed.", 412)
		return
	}
	status := "phoneError"
	if note.Paused {
		status = "paused"
		for _, active := range s.active {
			if active.key == key {
				active.stop()
			}
		}
	}
	s.progress.update(key, note.media, reply{Status: status})
	w.WriteHeader(http.StatusNoContent)
}
