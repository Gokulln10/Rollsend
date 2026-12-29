package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	desk := s.desktop("/private", nil, prefs, first, "", nil)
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
	entries, err := os.ReadDir(filepath.Join(s.folder, stateDir))
	if err != nil || len(entries) != 0 {
		t.Fatal("stale data written to new folder")
	}
	selectFolder(desk, first, "", 204)
}

// The Windows dialog's OK button must commit the selection without a second
// form submission. Run the real receiver API against that selected path.
func TestPickerThenMultipleVideos(t *testing.T) {
	initial := t.TempDir()
	chosen := filepath.Join(t.TempDir(), "My videos & photos")
	if err := os.Mkdir(chosen, 0700); err != nil {
		t.Fatal(err)
	}
	prefs := filepath.Join(t.TempDir(), "destination.txt")
	s := receiver{token: token()}
	if err := s.setFolder(initial, ""); err != nil {
		t.Fatal(err)
	}
	selection := chosen
	desk := s.desktop("/pc", []string{"http://127.0.0.1/"}, prefs, initial, "", func(_ context.Context, current string) (string, error) {
		if current != s.folder {
			t.Fatal("picker started in the wrong folder")
		}
		return selection, nil
	})
	browse := func(status int) {
		t.Helper()
		w := httptest.NewRecorder()
		desk.ServeHTTP(w, httptest.NewRequest("POST", "/pc/browse", nil))
		if w.Code != status {
			t.Fatalf("browse: %d %s", w.Code, w.Body)
		}
	}
	browse(204)
	if s.folder != chosen {
		t.Fatal("picker result is only a draft")
	}
	saved, err := os.ReadFile(prefs)
	if err != nil || string(saved) != chosen {
		t.Fatal("could not restore chosen path")
	}
	version := s.version
	selection = ""
	browse(200)
	selection = filepath.Join(chosen, "missing")
	browse(400)
	if s.version != version || s.folder != chosen {
		t.Fatal("failed or cancelled pick changed the folder")
	}

	// The previous location should never be needed for future uploads.
	if err := os.Remove(filepath.Join(initial, ".rollsend")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(initial); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	post := func(endpoint string, data []byte) reply {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/"+endpoint, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("X-Rollsend-Destination", version)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var result reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body)
		}
		return result
	}
	for i, name := range []string{"clip.mov", "second.mp4"} {
		data := bytes.Repeat([]byte{byte(i + 1)}, chunk+31)
		hash := fmt.Sprintf("%x", sha256.Sum256(data))
		meta, _ := json.Marshal(media{Name: name, Hash: hash, Size: int64(len(data))})
		if result := post("check", meta); result.Status != "upload" {
			t.Fatal(result)
		}
		for offset := 0; offset < len(data); offset += chunk {
			end := min(offset+chunk, len(data))
			endpoint := fmt.Sprintf("chunk?hash=%s&size=%d&offset=%d", hash, len(data), offset)
			if end == len(data) {
				endpoint += "&name=" + url.QueryEscape(name) + "&zone=UTC"
			}
			result := post(endpoint, data[offset:end])
			if end == len(data) && (result.Status != "saved" || result.Name != "Unknown Date/"+name) {
				t.Fatalf("final chunk did not publish the video: %#v", result)
			}
			if result.Offset != int64(end) {
				t.Fatal(result)
			}
		}
		// No separate finalization request is needed, even if the phone disconnects.
		contents, e := os.ReadFile(filepath.Join(chosen, undated, name))
		if e != nil || !bytes.Equal(contents, data) {
			t.Fatalf("wrong saved file: %v", e)
		}
		if result := post("check", meta); result.Status != "duplicate" {
			t.Fatal(result)
		}
	}
	if _, err := os.Stat(initial); !os.IsNotExist(err) {
		t.Fatal("default folder was recreated")
	}
}
