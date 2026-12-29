package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const largeFile = 64 << 20
const stateDir = ".rollsend"

var digest = regexp.MustCompile("^[a-f0-9]{64}$")
var forbidden = regexp.MustCompile("[[:cntrl:]<>:\"/\\\\|?*]")
var format = regexp.MustCompile("(?i)^[.](jpe?g|jfif|png|gif|webp|avif|heic|heif|tiff?|bmp|dng|raw|arw|cr[23]|nef|orf|raf|rw2|mov|mp4|m4v|avi|webm|mkv|3gp|3g2|mpg|mpeg|mts|m2ts|aae)$")

type receiver struct {
	folder, token, version string
	mu                     sync.Mutex
	progress               transferLog
	active                 map[string]*uploadStream
}
type media struct {
	Name, Hash, TimeZone string
	Size                 int64
	batch                *batchProgress
}
type reply struct {
	Offset int64
	Status string
	Name   string
}

func safe(name string) bool {
	return len(name) <= 255 && filepath.IsLocal(name) && filepath.Base(name) == name && !forbidden.MatchString(name) && format.MatchString(filepath.Ext(name)) && !strings.HasPrefix(name, ".")
}

// The index stores slash-separated paths relative to this backup. Earlier
// releases recorded just the original filename, which is still valid.
func savedPath(name string) bool {
	parts := strings.Split(name, "/")
	if !safe(parts[len(parts)-1]) {
		return false
	}
	switch len(parts) {
	case 1:
		return true
	case 2:
		return parts[0] == undated
	case 3:
		dir := parts[0] + "/" + parts[1]
		date, err := time.Parse(monthLayout, dir)
		return err == nil && date.Format(monthLayout) == dir
	}
	return false
}

func (s *receiver) api(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, msg string) { http.Error(w, msg, code) }
	if r.Header.Get("Authorization") != "Bearer "+s.token {
		fail(401, "Scan the current QR code to reconnect.")
		return
	}
	if r.URL.Path == "/api/batch" {
		s.batchNotice(w, r)
		return
	}
	if r.URL.Path == "/api/pair" {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.folder == "" {
			fail(507, "Select a save folder on the PC first.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(s.version)
		return
	}
	var m media
	var offset int64
	uploading := r.URL.Path == "/api/upload"
	preparing := r.URL.Path == "/api/prepare"
	if preparing || r.URL.Path == "/api/check" {
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&m) != nil {
			fail(400, "Invalid file information")
			return
		}
	} else {
		q := r.URL.Query()
		m.Hash = q.Get("hash")
		var err error
		m.Size, err = strconv.ParseInt(q.Get("size"), 10, 64)
		if err != nil {
			fail(400, "Invalid size")
			return
		}
		offset, err = strconv.ParseInt(q.Get("offset"), 10, 64)
		if err != nil || offset < 0 || offset >= m.Size {
			fail(400, "Invalid offset")
			return
		}
		m.Name, m.TimeZone = q.Get("name"), q.Get("zone")
	}
	if len(m.Name) > 180 || !safe(m.Name) {
		fail(400, "Unsupported file type or filename. Try a shorter, Windows-compatible name.")
		return
	}
	if (!preparing && !digest.MatchString(m.Hash)) || m.Size <= 0 || m.Size > 1<<40 {
		fail(400, "Invalid hash or file size")
		return
	}
	// The sender can identify a transfer before its checksum is available.
	// This identifier is for display only, never for storage or deduplication.
	key := r.Header.Get("X-Rollsend-Transfer")
	if len(key) > 48 || (preparing && key == "") {
		fail(400, "Invalid transfer identifier")
		return
	}
	if key == "" {
		key = m.Hash
	}
	m.batch = readBatch(r, m.Size)
	if uploading && r.ContentLength != m.Size-offset {
		fail(422, "Incomplete upload. Send exactly the remaining bytes.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folder == "" || r.Header.Get("X-Rollsend-Destination") != s.version {
		fail(412, "The PC save folder changed. Resume to send remaining files to the new folder.")
		return
	}
	if preparing {
		s.progress.update(key, m, reply{Status: "preparing"})
		w.WriteHeader(http.StatusNoContent)
		return
	}
	part := filepath.Join(stateDir, fmt.Sprintf("%s-%d.part", m.Hash, m.Size))
	if active := s.active[part]; active != nil {
		// A reconnect can arrive before TCP detects that the old request died.
		if !uploading && key == active.key {
			active.stop()
		}
		fail(409, "Upload still closing. Check the resume position again.")
		return
	}
	if !uploading {
		s.progress.update(key, m, reply{Status: "checking"})
	}
	root, err := os.OpenRoot(s.folder)
	if err != nil {
		s.progress.update(key, m, reply{Status: "unavailable"})
		fmt.Printf("Cannot open destination: %v\n", err)
		fail(507, "The selected folder is unavailable. Check the drive on the PC.")
		return
	}
	defer root.Close()
	if uploading {
		status, err := s.receive(w, r, root, part, m, key, offset)
		// The folder may have changed while the request waited for data.
		// Keep even a late disk error out of the new destination's history.
		if r.Header.Get("X-Rollsend-Destination") != s.version {
			fail(412, "The PC save folder changed. Resume to use the new folder.")
			return
		}
		if err != nil {
			if status == http.StatusInsufficientStorage {
				s.progress.update(key, m, reply{Status: "failed"})
				fmt.Printf("Transfer failed in %s: %v\n", s.folder, err)
				fail(status, "Check free space and folder permissions on the PC.")
			} else {
				fail(status, err.Error())
			}
			return
		}
		s.progress.update(key, m, reply{Status: "verifying", Offset: m.Size})
	}
	out, err := check(root, m, part)
	if err != nil {
		s.progress.update(key, m, reply{Status: "failed"})
		fmt.Printf("Transfer failed in %s: %v\n", s.folder, err)
		fail(507, "Check free space and folder permissions on the PC.")
		return
	}
	s.progress.update(key, m, out)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

func matches(root *os.Root, path string, m media) (bool, error) {
	f, err := root.Open(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return n == m.Size && fmt.Sprintf("%x", h.Sum(nil)) == m.Hash, err
}

func check(root *os.Root, m media, part string) (reply, error) {
	var empty reply
	index := filepath.Join(stateDir, m.Hash+".name")
	name, err := root.ReadFile(index)
	if err != nil && !os.IsNotExist(err) {
		return empty, err
	}
	if savedPath(string(name)) {
		ok, e := matches(root, filepath.FromSlash(string(name)), m)
		if e != nil {
			return empty, e
		}
		if ok {
			root.Remove(part)
			fmt.Printf("Already saved: %s\n", filepath.Join(root.Name(), string(name)))
			return reply{m.Size, "duplicate", string(name)}, nil
		}
	}
	info, err := root.Stat(part)
	if os.IsNotExist(err) {
		if m.Size >= largeFile {
			fmt.Printf("Ready for %s (%s), %d bytes\n", m.Name, m.Hash[:12], m.Size)
		}
		return reply{0, "upload", ""}, nil
	}
	if err != nil {
		return empty, err
	}
	if info.Size() < m.Size {
		return reply{info.Size(), "upload", ""}, nil
	}
	if m.Size >= largeFile {
		fmt.Printf("Verifying %s (%s) before saving...\n", m.Name, m.Hash[:12])
	}
	ok, err := matches(root, part, m)
	if err != nil {
		return empty, err
	}
	if !ok {
		fmt.Printf("Verification failed for %s (%d bytes). Original file not saved.\n", m.Name, m.Size)
		return reply{0, "corrupt", ""}, root.Remove(part)
	}
	f, err := root.Open(part)
	if err != nil {
		return empty, err
	}
	dir := filepath.FromSlash(captureFolder(f, m))
	f.Close()
	if err = root.MkdirAll(dir, 0700); err != nil {
		return empty, err
	}
	ext := filepath.Ext(m.Name)
	for i := 0; ; i++ {
		dest := m.Name
		if i > 0 {
			dest = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(m.Name, ext), i, ext)
		}
		path := filepath.Join(dir, dest)
		// Create without replacing an existing file, even if another program writes it.
		err = root.Link(part, path)
		if os.IsExist(err) {
			same, e := matches(root, path, m)
			if e != nil {
				return empty, e
			}
			if !same {
				continue
			}
		} else if err != nil {
			return empty, err
		}
		relative := filepath.ToSlash(path)
		if err = root.WriteFile(index, []byte(relative), 0600); err != nil {
			return empty, err
		}
		if err = root.Remove(part); err != nil {
			return empty, err
		}
		fmt.Printf("%s  Saved %s (%d bytes)\n", time.Now().Format("15:04:05"), filepath.Join(root.Name(), path), m.Size)
		return reply{m.Size, "saved", relative}, nil
	}
}
