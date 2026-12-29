package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// One explicitly started import per desktop, independent of page refreshes.
// The LAN listener never exposes these endpoints or a directory listing.
type importReport struct {
	Folder, Destination, Message           string
	Running, Stopping                      bool
	Total, Saved, Skipped, Failed, Ignored int
	Errors                                 []string
}

type inboxJob struct {
	mu     sync.Mutex
	report importReport
}

func (s *receiver) importRoutes(mux *http.ServeMux, key string) {
	var job inboxJob
	mux.HandleFunc("GET "+key+"/import", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		job.mu.Lock()
		report := job.report
		job.mu.Unlock()
		json.NewEncoder(w).Encode(report)
	})
	mux.HandleFunc("POST "+key+"/stop-import", func(w http.ResponseWriter, r *http.Request) {
		job.mu.Lock()
		job.report.Stopping = job.report.Running
		job.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST "+key+"/import", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		folder, version, zone := r.PostFormValue("folder"), r.PostFormValue("version"), r.PostFormValue("zone")
		s.mu.Lock()
		dest, valid := s.folder, s.folder != "" && s.version == version
		s.mu.Unlock()
		if !valid {
			http.Error(w, "Check the current backup folder before importing.", 412)
			return
		}
		root, err := openInbox(folder, dest)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		job.mu.Lock()
		defer job.mu.Unlock()
		if job.report.Running {
			root.Close()
			http.Error(w, "An import is already running.", 409)
			return
		}
		job.report = importReport{Folder: folder, Destination: dest, Running: true, Message: "Scanning inbox…"}
		go job.run(s, root, version, zone)
		w.WriteHeader(http.StatusAccepted)
	})
}

func openInbox(folder, dest string) (*os.Root, error) {
	if !filepath.IsAbs(folder) || strings.HasPrefix(filepath.ToSlash(folder), "//") {
		return nil, errors.New("Choose the local Windows folder you shared with the iPhone.")
	}
	src, err := filepath.EvalSymlinks(folder)
	if err != nil || filepath.Dir(src) == src {
		return nil, errors.New("Choose an existing inbox folder, not an entire drive.")
	}
	backup, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return nil, errors.New("Check that the backup drive is connected.")
	}
	// Compare both ways, including aliases and mixed casing on Windows.
	for _, pair := range [][2]string{{src, backup}, {backup, src}} {
		if rel, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(rel) {
			return nil, errors.New("Choose separate folders. The inbox and backup cannot contain each other.")
		}
	}
	root, err := os.OpenRoot(src)
	if err != nil {
		return nil, errors.New("Cannot open the inbox. Check folder permissions.")
	}
	return root, nil
}

func (j *inboxJob) run(s *receiver, root *os.Root, version, zone string) {
	defer root.Close()
	message := "Import complete"
	defer func() {
		j.mu.Lock()
		defer j.mu.Unlock()
		j.report.Running, j.report.Stopping, j.report.Message = false, false, message
	}()
	var paths []string
	err := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.report.Stopping {
			return fs.SkipAll
		}
		if path == "." {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
		} else if d.Type().IsRegular() && !strings.HasPrefix(d.Name(), ".") && format.MatchString(filepath.Ext(d.Name())) {
			paths = append(paths, filepath.FromSlash(path))
		} else {
			j.report.Ignored++
		}
		return nil
	})
	if err != nil {
		message = "Scan failed. Check inbox permissions and try again."
		log.Printf("Inbox scan: %v", err)
		return
	}
	j.mu.Lock()
	if j.report.Stopping {
		j.mu.Unlock()
		message = "Import stopped"
		return
	}
	j.report.Total, j.report.Message = len(paths), "Importing…"
	j.mu.Unlock()
	if len(paths) == 0 {
		message = "No supported files found"
	}
	for _, path := range paths {
		j.mu.Lock()
		stop := j.report.Stopping
		j.mu.Unlock()
		if stop {
			message = "Import stopped"
			return
		}
		out, code, err := s.importFile(root, path, version, zone)
		j.mu.Lock()
		switch {
		case err != nil:
			j.report.Failed++
			message = "Some files need attention"
			log.Printf("Inbox file %s: %v", path, err)
			if len(j.report.Errors) < 10 {
				j.report.Errors = append(j.report.Errors, path+" — "+err.Error())
			}
		case out.Status == "duplicate":
			j.report.Skipped++
		default:
			j.report.Saved++
		}
		j.mu.Unlock()
		if code == 412 || code == 507 {
			message = "Import stopped. Check the backup folder and restart the import."
			return
		}
	}
}

// Read the source once for an authoritative hash before copying. Reuse the
// receiver's verified duplicate index, resumable partials and atomic save.
// A shared inbox file must never be hard-linked into the private backup.
func (s *receiver) importFile(root *os.Root, path, version, zone string) (reply, int, error) {
	m := media{Name: filepath.Base(path), TimeZone: zone, local: true}
	if len(m.Name) > 180 || !safe(m.Name) {
		return reply{}, 400, errors.New("Shorten the filename and retry.")
	}
	f, err := openOriginal(root, path)
	if err != nil {
		return reply{}, 400, fmt.Errorf("Wait for the export to finish and retry. %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > 1<<40 {
		return reply{}, 400, errors.New("Empty, unreadable or unsupported file.")
	}
	m.Size = info.Size()
	key := token()
	s.mu.Lock()
	if s.version != version {
		s.mu.Unlock()
		return reply{}, 412, errors.New("Backup folder changed.")
	}
	s.progress.update(key, m, reply{Status: "hashing"})
	s.mu.Unlock()
	fail := func(code int, msg string) (reply, int, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.version == version {
			s.progress.update(key, m, reply{Status: "importError"})
		}
		return reply{}, code, errors.New(msg)
	}
	unchanged := func() (string, error) {
		now, err := f.Stat()
		if err != nil || now.Size() != m.Size || !now.ModTime().Equal(info.ModTime()) {
			return "", errors.New("Inbox file changed. Wait for the export to finish and retry.")
		}
		return m.Hash, nil
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, m.Size); err != nil {
		return fail(400, "Cannot read the complete file. Check the export and retry.")
	}
	m.Hash = fmt.Sprintf("%x", h.Sum(nil))
	if _, err := unchanged(); err != nil {
		return fail(400, err.Error())
	}
	for attempt := 0; attempt < 2; attempt++ {
		out, code, msg := s.transfer(m, key, version, false, nil)
		if code == 0 && out.Status == "upload" {
			length := m.Size - out.Offset
			in := &incoming{
				body: io.NewSectionReader(f, out.Offset, length), control: f,
				offset: out.Offset, length: length, checksum: unchanged,
			}
			out, code, msg = s.transfer(m, key, version, false, in)
		}
		if code != 0 {
			if code == 422 {
				msg = "Cannot copy a stable file. Wait for the export to finish and retry."
			}
			return fail(code, msg)
		}
		if out.Status == "saved" || out.Status == "duplicate" {
			return out, 0, nil
		}
		// A corrupt partial has been discarded. Retry from byte zero once.
	}
	return fail(400, "Verification failed twice. Check the inbox file.")
}
