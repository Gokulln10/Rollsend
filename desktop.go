package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/skip2/go-qrcode"
)

//go:embed desktop.html
var desktopHTML string

// Test the same operations used to publish a file before switching directories.
// A disconnected drive or an unsupported filesystem must leave the old choice intact.
func (s *receiver) setFolder(dir, prefs string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("use an absolute path")
	}
	dir = filepath.Clean(dir)
	if strings.EqualFold(filepath.Base(dir), stateDir) {
		return fmt.Errorf("reserved state directory")
	}
	state := filepath.Join(dir, stateDir)
	if err := os.Mkdir(state, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	probe, err := os.CreateTemp(state, "probe-")
	if err != nil {
		return err
	}
	defer os.Remove(probe.Name())
	if err = probe.Close(); err != nil {
		return err
	}
	link := filepath.Join(dir, ".rollsend-"+filepath.Base(probe.Name()))
	if err = os.Link(probe.Name(), link); err != nil {
		return err
	}
	if err = os.Remove(link); err != nil {
		return err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if prefs != "" {
		if err = os.MkdirAll(filepath.Dir(prefs), 0700); err != nil {
			return err
		}
		f, e := os.CreateTemp(filepath.Dir(prefs), "destination-")
		if e != nil {
			return e
		}
		defer os.Remove(f.Name())
		_, e = f.WriteString(dir)
		err = f.Close()
		if e != nil {
			return e
		}
		if err != nil {
			return err
		}
		if err = os.Rename(f.Name(), prefs); err != nil {
			return err
		}
	}
	if s.folder != dir {
		for _, active := range s.active {
			active.stop()
		}
		s.folder, s.version = dir, token()
		s.index = nil
		s.progress.reset(s.version)
		log.Printf("Active save folder: %s", dir)
	}
	return nil
}

// Only the loopback pairing page can open this dialog. No path is evaluated as code.
func browseFolder(ctx context.Context, current string) (string, error) {
	const script = `
 $ErrorActionPreference='Stop'
 Add-Type -AssemblyName System.Windows.Forms
 [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)
 $dialog = New-Object System.Windows.Forms.FolderBrowserDialog
 if ($env:ROLLSEND_CURRENT) {
   $dialog.Description = 'Choose where to save incoming Rollsend photos and videos'
   $dialog.SelectedPath = $env:ROLLSEND_CURRENT
 } else {
   $dialog.Description = 'Choose the shared inbox or a finished batch to import'
 }
 $owner = New-Object System.Windows.Forms.Form
 $owner.TopMost = $true
 $owner.ShowInTaskbar = $false
 $owner.Opacity = 0
 try {
   $owner.Show()
   if ($dialog.ShowDialog($owner) -eq [System.Windows.Forms.DialogResult]::OK) {
     [Console]::Write($dialog.SelectedPath)
   }
 } finally { $dialog.Dispose(); $owner.Dispose() }`
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
	cmd.Env = append(os.Environ(), "ROLLSEND_CURRENT="+current)
	data, err := cmd.Output()
	return string(data), err
}

type folderPicker func(context.Context, string) (string, error)

func (s *receiver) desktop(key string, urls []string, prefs, initial, warning string, pick folderPicker) http.Handler {
	mux := http.NewServeMux()
	page := template.Must(template.New("desktop").Parse(desktopHTML))
	mux.HandleFunc("GET "+key+"/progress", func(w http.ResponseWriter, r *http.Request) {
		files, version := s.progress.snapshot()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Rollsend-Destination", version)
		json.NewEncoder(w).Encode(files)
	})
	mux.HandleFunc("GET "+key, func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		dir, version := s.folder, s.version
		s.mu.Unlock()
		links := urls
		message := ""
		if dir == "" {
			dir = initial
			message = warning
			links = nil
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		page.Execute(w, struct {
			Links                         []string
			Folder, Key, Warning, Version string
			Windows                       bool
		}{links, dir, key, message, version, pick != nil})
	})
	for i, url := range urls {
		png, e := qrcode.Encode(url, qrcode.Medium, 520)
		if e != nil {
			log.Fatal(e)
		}
		mux.HandleFunc(fmt.Sprintf("GET %s/%d", key, i), func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "no-store")
			w.Write(png)
		})
	}
	activate := func(w http.ResponseWriter, dir string) {
		if err := s.setFolder(dir, prefs); err != nil {
			log.Printf("Cannot select save folder %q: %v", dir, err)
			http.Error(w, "Choose an existing writable folder on an NTFS drive. The save location has not changed.", 400)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
	var picking sync.Mutex
	s.importRoutes(mux, key)
	if pick != nil {
		browse := func(w http.ResponseWriter, r *http.Request) {
			if !picking.TryLock() {
				http.Error(w, "The folder picker is already open.", 409)
				return
			}
			defer picking.Unlock()
			s.mu.Lock()
			current := s.folder
			s.mu.Unlock()
			inbox := r.URL.Path == key+"/inbox"
			if inbox {
				current = ""
			} else if current == "" {
				current = initial
			}
			dir, err := pick(r.Context(), current)
			if err != nil {
				http.Error(w, "Could not open the folder picker. Paste a folder path instead.", 500)
				return
			}
			if dir == "" {
				// Cancel leaves the current folder and any pending edit untouched.
				w.WriteHeader(http.StatusOK)
				return
			}
			if inbox {
				// The PC must explicitly start an import. Browsing the inbox
				// never switches the backup destination or changes file sharing.
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(dir)
				return
			}
			activate(w, dir)
		}
		mux.HandleFunc("POST "+key+"/browse", browse)
		mux.HandleFunc("POST "+key+"/inbox", browse)
	}
	mux.HandleFunc("POST "+key+"/folder", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		activate(w, r.PostFormValue("folder"))
	})
	return http.NewCrossOriginProtection().Handler(mux)
}
