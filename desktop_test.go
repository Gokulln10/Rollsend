package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectFolder(t *testing.T) {
	s := receiver{token: token()}
	first := t.TempDir()
	second := filepath.Join(t.TempDir(), "Photos & videos")
	if err := os.Mkdir(second, 0700); err != nil {
		t.Fatal(err)
	}
	prefs := filepath.Join(t.TempDir(), "config", "destination.txt")
	if err := s.setFolder(first, ""); err != nil {
		t.Fatal(err)
	}
	previous := s.version
	desk := s.desktop("/private", nil, prefs, first, "")
	selectFolder := func(h http.Handler, dir, origin string, status int) {
		t.Helper()
		values := url.Values{"folder": {dir}}
		req := httptest.NewRequest("POST", "/private/folder", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %v %s", dir, w.Code, w.Body.String())
		}
	}
	selectFolder(s.handler(), second, "", 405)
	selectFolder(desk, second, "http://example.invalid", 403)
	selectFolder(desk, filepath.Join(second, "missing"), "", 400)
	if previous != s.version || s.folder != first {
		t.Fatal("destination changed unexpectedly")
	}
	selectFolder(desk, second, "", 204)
	if previous == s.version || s.folder != second {
		t.Fatal("destination did not switch")
	}
	b, err := os.ReadFile(prefs)
	if err != nil || string(b) != second {
		t.Fatal("folder preference missing")
	}
	req := httptest.NewRequest("POST", "/api/chunk?hash="+strings.Repeat("a", 64)+"&size=1&offset=0", strings.NewReader("x"))
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("X-Rollsend-Destination", previous)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 412 {
		t.Fatalf("stale batch: %d", w.Code)
	}
	entries, err := os.ReadDir(s.state)
	if err != nil || len(entries) != 0 {
		t.Fatal("stale data written to new folder")
	}
	selectFolder(desk, first, "", 204)
}
