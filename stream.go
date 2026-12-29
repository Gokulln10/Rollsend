package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"
	"time"
)

// One owner per partial file. Changes to the destination, pause and reconnect
// can interrupt a blocked read without waiting for a dead Wi-Fi connection.
type uploadStream struct {
	mu      sync.Mutex
	key     string
	control *http.ResponseController
	stopped bool
}

func (u *uploadStream) stop() {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.stopped = true
	u.control.SetReadDeadline(time.Now())
}

func (u *uploadStream) readBlock(body io.Reader, buf []byte) (int, error) {
	u.mu.Unlock()
	defer u.mu.Lock()
	return io.ReadFull(body, buf)
}

// Called with s.mu held. Reserve the partial before releasing the receiver
// lock so unrelated streams can write while another file syncs or verifies.
func (s *receiver) receive(w http.ResponseWriter, r *http.Request, root *os.Root, part string, m media, key string, offset int64) (status int, err error) {
	const storage = http.StatusInsufficientStorage
	flags := os.O_WRONLY
	if offset == 0 {
		flags |= os.O_CREATE
	}
	f, err := root.OpenFile(part, flags, 0600)
	if os.IsNotExist(err) && offset > 0 {
		return 409, errors.New("Partial file missing. Check the resume position again.")
	}
	if err != nil {
		return storage, err
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			status, err = storage, closeErr
		}
	}()
	info, err := f.Stat()
	if err != nil {
		return storage, err
	}
	if info.Size() != offset {
		return 409, errors.New("Resume position changed")
	}

	if s.active == nil {
		s.active = make(map[string]*uploadStream)
	}
	u := &uploadStream{key: key, control: http.NewResponseController(w)}
	s.active[part] = u
	defer delete(s.active, part)
	// Folder changes and pauses take s.mu before u.mu. Drop the stream lock
	// before reacquiring s.mu to close the file and publish the result.
	u.mu.Lock()
	s.mu.Unlock()
	defer s.mu.Lock()
	defer u.mu.Unlock()

	buf := make([]byte, min(m.Size-offset, 256<<10))
	lastSync, reported := offset, offset
	lastUpdate := time.Now()
	for offset < m.Size {
		// Renew the body deadline so even an hours-long upload can progress.
		u.control.SetReadDeadline(time.Now().Add(2 * time.Minute))
		n, readErr := u.readBlock(r.Body, buf[:min(int64(len(buf)), m.Size-offset)])
		if u.stopped {
			break
		}
		if n > 0 {
			if _, err = f.WriteAt(buf[:n], offset); err != nil {
				return storage, err
			}
			offset += int64(n)
		}
		// Checkpoint large transfers without forcing a disk flush or a new
		// network round trip for every progress update.
		if offset-lastSync >= 64<<20 {
			if err = f.Sync(); err != nil {
				return storage, err
			}
			lastSync = offset
		}
		if offset > reported && offset < m.Size && (offset>>20 > reported>>20 || time.Since(lastUpdate) >= 250*time.Millisecond) {
			s.progress.update(key, m, reply{Status: "upload", Offset: offset})
			if m.Size >= largeFile && (reported == 0 || offset*4/m.Size > reported*4/m.Size) {
				fmt.Printf("Receiving %s: %d of %d bytes on disk\n", m.Name, offset, m.Size)
			}
			reported, lastUpdate = offset, time.Now()
		}
		if readErr != nil {
			break
		}
	}
	if offset > lastSync {
		if err = f.Sync(); err != nil {
			return storage, err
		}
	}
	if offset != m.Size {
		if reported != offset && !u.stopped {
			s.progress.update(key, m, reply{Status: "upload", Offset: offset})
		}
		return 422, errors.New("Upload interrupted. Check the resume position again.")
	}
	return 0, nil
}
