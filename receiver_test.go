package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func desktopProgress(t *testing.T, desk http.Handler) []transfer {
	t.Helper()
	w := httptest.NewRecorder()
	desk.ServeHTTP(w, httptest.NewRequest("GET", "/pc/progress", nil))
	var files []transfer
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &files) != nil {
		t.Fatalf("progress: %d %s", w.Code, w.Body)
	}
	return files
}

func TestBatchNotices(t *testing.T) {
	s := receiver{token: token()}
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	desk := s.desktop("/pc", nil, "", s.folder, "", nil)
	h := s.handler()
	b := batchProgress{Total: 2, Size: 12, Saved: 1, Confirmed: 7}
	send := func(auth, version string, summary batchProgress, want int) {
		t.Helper()
		body, _ := json.Marshal(media{Name: "next.mov", Size: 5})
		header, _ := json.Marshal(summary)
		req := httptest.NewRequest("POST", "/api/batch", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("X-Rollsend-Destination", version)
		req.Header.Set("X-Rollsend-Transfer", "next")
		req.Header.Set("X-Rollsend-Batch", string(header))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("expected %d, got %d %s", want, w.Code, w.Body)
		}
	}
	send("wrong", s.version, b, 401)
	send(s.token, "stale", b, 412)
	invalid := b
	invalid.Confirmed++
	send(s.token, s.version, invalid, 400)
	invalid = b
	invalid.Failed++
	send(s.token, s.version, invalid, 400)
	if len(desktopProgress(t, desk)) != 0 {
		t.Fatal("invalid notice affected progress")
	}
	send(s.token, s.version, b, 204)
	files := desktopProgress(t, desk)
	if len(files) != 1 || files[0].Status != "phoneError" || files[0].Received != 0 || files[0].Batch == nil || *files[0].Batch != b {
		t.Fatalf("unexpected phone error progress: %+v", files)
	}
}

func TestPrivateProgress(t *testing.T) {
	s := receiver{token: token()}
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	desk := s.desktop("/pc", nil, "", s.folder, "", nil)
	for _, tc := range []struct {
		handler http.Handler
		path    string
	}{{h, "/pc/progress"}, {h, "/api/progress"}, {desk, "/progress"}} {
		w := httptest.NewRecorder()
		tc.handler.ServeHTTP(w, httptest.NewRequest("GET", tc.path, nil))
		if w.Code != 404 {
			t.Fatalf("progress exposed at %s: %d", tc.path, w.Code)
		}
	}
	const size = chunk + 1
	const name = "test.mov"
	hash := fmt.Sprintf("%x", sha256.Sum256(make([]byte, size)))
	notice, _ := json.Marshal(media{Name: name, Size: size})
	meta, _ := json.Marshal(media{Name: name, Size: size, Hash: hash})
	post := func(endpoint, auth, dest string, data []byte, status int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/"+endpoint, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+auth)
		req.Header.Set("X-Rollsend-Destination", dest)
		req.Header.Set("X-Rollsend-Transfer", "video")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body)
		}
	}
	expect := func(status string, n int64) {
		t.Helper()
		files := desktopProgress(t, desk)
		if len(files) != 1 || files[0].Name != name || files[0].Status != status || files[0].Received != n || files[0].Size != size || files[0].Path != "" {
			t.Fatalf("want %s at %d bytes, got %+v", status, n, files)
		}
	}
	post("prepare", "bad", s.version, notice, 401)
	post("prepare", s.token, "old", notice, 412)
	if len(desktopProgress(t, desk)) != 0 {
		t.Fatal("invalid notice affected progress")
	}
	post("prepare", s.token, s.version, notice, 204)
	expect("preparing", 0)
	post("check", s.token, s.version, meta, 200)
	expect("upload", 0)
	path := fmt.Sprintf("chunk?hash=%s&size=%d&offset=", hash, size)
	post(path+"0", s.token, s.version, []byte("short"), 422)
	expect("upload", 0)
	post(path+"0", s.token, s.version, make([]byte, chunk), 200)
	post("prepare", s.token, s.version, notice, 204) // A late notification cannot rewind the meter.
	expect("upload", chunk)
	post("check", s.token, s.version, meta, 200)
	expect("upload", chunk)
	post(fmt.Sprintf("%s%d&name=%s", path, chunk, name), s.token, s.version, []byte{1}, 200)
	expect("corrupt", 0)
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	if len(desktopProgress(t, desk)) != 0 {
		t.Fatal("history followed the user into another folder")
	}
}

func TestValidation(t *testing.T) {
	dir := t.TempDir()
	s := receiver{folder: dir, token: token()}
	if err := os.Mkdir(filepath.Join(dir, stateDir), 0700); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	post := func(path, auth, body string, code int, want string) {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/"+path, bytes.NewBufferString(body))
		req.Header.Set("Authorization", "Bearer "+auth)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		if r.Code != code || !bytes.Contains(r.Body.Bytes(), []byte(want)) {
			t.Fatalf("%s: %d %s", path, r.Code, r.Body)
		}
	}
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("abc")))
	meta := func(name string) string { return fmt.Sprintf(`{"Name":%q,"Size":3,"Hash":"%s"}`, name, hash) }
	path := "chunk?hash=" + hash + "&size=3&offset=0"
	post("pair", "wrong", "", 401, "")
	post("check", "wrong", meta("a.jpg"), 401, "")
	post(path, "wrong", "abc", 401, "")
	for _, name := range []string{"../a.jpg", "..\\a.jpg", "a.jpg.exe", "a:stream.jpg", ".a.jpg"} {
		post("check", s.token, meta(name), 400, "")
	}
	post(path, s.token, "ab", 422, "Incomplete")
	post(path+"&name=..%2Fa.mov", s.token, "abc", 400, "Unsupported")
	post(path, s.token, "xyz", 200, "upload")
	post(path, s.token, "abc", 409, "")
	post("check", s.token, meta("a.jpg"), 200, "corrupt")
	if _, err := os.Stat(filepath.Join(dir, undated, "a.jpg")); !os.IsNotExist(err) {
		t.Fatal("unverified file published")
	}
	post(path, s.token, "abc", 200, "upload")
	post("check", s.token, meta("a.jpg"), 200, "saved")
	post("check", s.token, meta("b.jpg"), 200, "duplicate")
	if err := os.WriteFile(filepath.Join(dir, undated, "a.jpg"), []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	post("check", s.token, meta("a.jpg"), 200, "upload")
}

// Run on the Windows release runner using bounded memory and an actual
// temporary directory. The filename supplies the date for this synthetic MP4.
func TestLargeVideoTransfer(t *testing.T) {
	if os.Getenv("ROLLSEND_LARGE_TEST") != "1" {
		t.Skip("set ROLLSEND_LARGE_TEST=1 for the 500 MiB transfer test")
	}
	dir := t.TempDir()
	s := receiver{token: token()}
	if err := s.setFolder(dir, ""); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	const size = 500*1024*1024 + 317
	block := make([]byte, chunk)
	sum := sha256.New()
	for pos := 0; pos < size; pos += chunk {
		block[0] = byte(pos / chunk)
		sum.Write(block[:min(chunk, size-pos)])
	}
	hash := fmt.Sprintf("%x", sum.Sum(nil))
	const name = "VID_20230825_081000.mp4"
	const relative = "2023/08 - August/" + name
	// The video follows a saved file and a skipped file and has one more file after it.
	batch := batchProgress{Total: 4, Saved: 1, Skipped: 1, Size: size + 5000, Confirmed: 2000, Rate: 1000000}
	summary, _ := json.Marshal(batch)
	desk := s.desktop("/pc", nil, "", dir, "", nil)
	meta, _ := json.Marshal(media{Name: name, Size: size, Hash: hash})
	start := httptest.NewRequest("POST", "/api/check", bytes.NewReader(meta))
	start.Header.Set("Authorization", "Bearer "+s.token)
	start.Header.Set("X-Rollsend-Destination", s.version)
	start.Header.Set("X-Rollsend-Batch", string(summary))
	h.ServeHTTP(httptest.NewRecorder(), start)
	for pos := 0; pos < size; pos += chunk {
		block[0] = byte(pos / chunk)
		n := min(chunk, size-pos)
		endpoint := fmt.Sprintf("/api/chunk?hash=%s&size=%d&offset=%d", hash, size, pos)
		if pos+n == size {
			endpoint += "&name=" + name
		}
		req := httptest.NewRequest("POST", endpoint, bytes.NewReader(block[:n]))
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("X-Rollsend-Destination", s.version)
		req.Header.Set("X-Rollsend-Batch", string(summary))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var result reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Offset != int64(pos+n) {
			t.Fatalf("offset %d: %d %s", pos, w.Code, w.Body)
		}
		if pos+n == size && (result.Status != "saved" || result.Name != relative) {
			t.Fatal(result)
		}
		files := desktopProgress(t, desk)
		if len(files) != 1 || files[0].Name != name || files[0].Received != int64(pos+n) || files[0].Size != size || files[0].Status != result.Status || files[0].Path != result.Name {
			t.Fatalf("PC progress after %d bytes: %+v", pos+n, files)
		}
		if files[0].Batch == nil || *files[0].Batch != batch {
			t.Fatalf("batch changed during upload: %+v", files[0].Batch)
		}
	}
	file, err := os.Open(filepath.Join(dir, filepath.FromSlash(relative)))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	actual := sha256.New()
	if _, err = io.Copy(actual, file); err != nil || !bytes.Equal(actual.Sum(nil), sum.Sum(nil)) {
		t.Fatalf("saved video mismatch: %v", err)
	}
}
