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
	index                  *quickIndex
}
type media struct {
	Name, Hash, Sample, TimeZone string
	Size                         int64
	batch                        *batchProgress
	local                        bool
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
		m.Hash, m.Sample = q.Get("hash"), q.Get("sample")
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
	m.batch = readBatch(r, m.Size)
	var in *incoming
	if uploading {
		in = &incoming{body: r.Body, control: http.NewResponseController(w), offset: offset, length: r.ContentLength}
	}
	out, code, msg := s.transfer(m, r.Header.Get("X-Rollsend-Transfer"), r.Header.Get("X-Rollsend-Destination"), preparing, in)
	if code != 0 {
		fail(code, msg)
		return
	}
	if preparing {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// HTTP probes, known-hash uploads and single-pass streams share the same
// destination checks, partial-file reservation, verification and publication.
func (s *receiver) transfer(m media, key, version string, preparing bool, in *incoming) (reply, int, string) {
	if len(m.Name) > 180 || !safe(m.Name) {
		return reply{}, 400, "Unsupported file type or filename. Try a shorter, Windows-compatible name."
	}
	if m.Size <= 0 || m.Size > 1<<40 || (m.Sample != "" && !digest.MatchString(m.Sample)) ||
		(m.Hash != "" && !digest.MatchString(m.Hash)) || (!preparing && m.Hash == "" && m.Sample == "") {
		return reply{}, 400, "Invalid hash or file size"
	}
	if len(key) > 48 || (key == "" && (preparing || m.Hash == "")) {
		return reply{}, 400, "Invalid transfer identifier"
	}
	if key == "" {
		key = m.Hash
	}
	if in != nil {
		if in.offset < 0 || in.offset >= m.Size || (m.Hash == "" && in.checksum == nil) {
			return reply{}, 400, "Invalid upload metadata"
		}
		if in.length != m.Size-in.offset {
			return reply{}, 422, "Incomplete upload. Send exactly the remaining bytes."
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	const changed = "The PC save folder changed. Resume to send remaining files to the new folder."
	if s.folder == "" || version != s.version {
		return reply{}, 412, changed
	}
	if preparing {
		s.progress.update(key, m, reply{Status: "preparing"})
		return reply{}, 0, ""
	}
	part := legacyPart(m)
	if m.Sample != "" {
		part = filepath.Join(stateDir, quickKey(m)+".part")
	}
	if active := s.active[part]; active != nil {
		if in == nil && key == active.key {
			active.stop()
		}
		return reply{}, 409, "Upload still closing. Check the resume position again."
	}
	if in == nil {
		s.progress.update(key, m, reply{Status: "checking"})
	}
	root, err := os.OpenRoot(s.folder)
	if err != nil {
		s.progress.update(key, m, reply{Status: "unavailable"})
		fmt.Printf("Cannot open destination: %v\n", err)
		return reply{}, 507, "The selected folder is unavailable. Check the drive on the PC."
	}
	defer root.Close()
	storageError := func(err error) (reply, int, string) {
		s.progress.update(key, m, reply{Status: "failed"})
		fmt.Printf("Transfer failed in %s: %v\n", s.folder, err)
		return reply{}, 507, "Check free space and folder permissions on the PC."
	}
	if in != nil {
		status, err := s.receive(in, root, part, &m, key)
		if version != s.version {
			return reply{}, 412, changed
		}
		if err != nil {
			if status == http.StatusInsufficientStorage {
				return storageError(err)
			}
			return reply{}, status, err.Error()
		}
		s.progress.update(key, m, reply{Status: "verifying", Offset: m.Size})
	}
	out, err := s.lookup(root, m, part)
	if err != nil {
		return storageError(err)
	}
	if out.Status == "saved" || out.Status == "duplicate" {
		if in != nil && out.Status == "duplicate" {
			root.Remove(part)
		}
		s.remember(root, m)
	}
	s.progress.update(key, m, out)
	return out, 0, ""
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
			// A partial keyed only by a sample can belong to another
			// selection. Checking for a duplicate must not discard it.
			if m.Sample == "" {
				root.Remove(part)
			}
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
