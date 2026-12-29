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

const testBlock = 4 << 20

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
	invalid = b
	invalid.Slot = 1
	send(s.token, s.version, invalid, 400)
	invalid.ID, invalid.Slot = "batch", 2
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
	const size = testBlock + 318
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
	path := fmt.Sprintf("upload?hash=%s&name=%s&size=%d&offset=", hash, name, size)
	post(path+"0", s.token, s.version, []byte("short"), 422)
	expect("upload", 0)
	// A broken connection after an arbitrary prefix must never publish a file.
	const partial = testBlock + 317
	req := httptest.NewRequest("POST", "/api/"+path+"0", bytes.NewReader(make([]byte, partial)))
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("X-Rollsend-Destination", s.version)
	req.Header.Set("X-Rollsend-Transfer", "video")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 422 {
		t.Fatal(w.Code, w.Body)
	}
	post("prepare", s.token, s.version, notice, 204)
	expect("upload", partial)
	post(path+"0", s.token, s.version, make([]byte, size), 409)
	post("check", s.token, s.version, meta, 200)
	expect("upload", partial)
	post(fmt.Sprintf("%s%d", path, partial), s.token, s.version, []byte{1}, 200)
	expect("corrupt", 0)
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	if len(desktopProgress(t, desk)) != 0 {
		t.Fatal("history followed the user into another folder")
	}
}

func TestParallelUploads(t *testing.T) {
	s := receiver{token: token()}
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	const size = 2 << 20
	const prefix = 1<<20 + 1
	var finish [2]func()
	for i := range finish {
		data := bytes.Repeat([]byte{byte(i + 1)}, size)
		body, writer := io.Pipe()
		defer writer.Close()
		endpoint := fmt.Sprintf("/api/upload?name=clip.mov&hash=%x&size=%d&offset=0", sha256.Sum256(data), size)
		req := httptest.NewRequest("POST", endpoint, body)
		req.ContentLength = size
		b, _ := json.Marshal(batchProgress{ID: "run", Slot: i, Total: 2, Size: 2 * size})
		req.Header.Set("Authorization", "Bearer "+s.token)
		req.Header.Set("X-Rollsend-Transfer", fmt.Sprint(i))
		req.Header.Set("X-Rollsend-Destination", s.version)
		req.Header.Set("X-Rollsend-Batch", string(b))
		w := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			defer body.Close()
			h.ServeHTTP(w, req)
		}()
		if _, err := writer.Write(data[:prefix]); err != nil {
			t.Fatal(err)
		}
		finish[i] = func() {
			t.Helper()
			if _, err := writer.Write(data[prefix:]); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			<-done
			var result reply
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Status != "saved" {
				t.Fatalf("upload %d: %d %s", i, w.Code, w.Body)
			}
			saved, err := os.ReadFile(filepath.Join(s.folder, filepath.FromSlash(result.Name)))
			if err != nil || !bytes.Equal(saved, data) {
				t.Fatalf("upload %d saved incorrect data: %v", i, err)
			}
		}
	}
	files, _ := s.progress.snapshot()
	if len(files) != 2 || !files[0].companion(files[1]) || files[0].Received != 1<<20 || files[1].Received != 1<<20 {
		t.Fatalf("missing concurrent streams: %+v", files)
	}
	// Same name, different contents. The second upload finishes first.
	finish[1]()
	finish[0]()
	files, _ = s.progress.snapshot()
	if len(files) != 2 || files[0].Path != undated+"/clip (1).mov" || files[1].Path != undated+"/clip.mov" {
		t.Fatalf("concurrent file collision: %+v", files)
	}
}

func TestChangeFolderDuringStream(t *testing.T) {
	old, next := t.TempDir(), t.TempDir()
	s := receiver{token: token()}
	if err := s.setFolder(old, ""); err != nil {
		t.Fatal(err)
	}
	h := s.handler()
	data := bytes.Repeat([]byte{42}, 2<<20)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	endpoint := fmt.Sprintf("/api/upload?name=moving.mov&hash=%s&size=%d&offset=0", hash, len(data))
	request := func(body io.Reader) *http.Request {
		r := httptest.NewRequest("POST", endpoint, body)
		r.ContentLength = int64(len(data))
		r.Header.Set("Authorization", "Bearer "+s.token)
		r.Header.Set("X-Rollsend-Destination", s.version)
		return r
	}
	body, writer := io.Pipe()
	defer writer.Close()
	r := request(body)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer body.Close()
		h.ServeHTTP(w, r)
	}()
	// Leave the receiver blocked in a network read after writing 1 MiB.
	if _, err := writer.Write(data[:(1<<20)+1]); err != nil {
		t.Fatal(err)
	}
	conflict := httptest.NewRecorder()
	h.ServeHTTP(conflict, request(bytes.NewReader(data)))
	if conflict.Code != http.StatusConflict {
		t.Fatalf("second writer got %d", conflict.Code)
	}
	if err := s.setFolder(next, ""); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	<-done
	if w.Code != http.StatusPreconditionFailed {
		t.Fatalf("interrupted upload: %d %s", w.Code, w.Body)
	}
	if files, _ := s.progress.snapshot(); len(files) != 0 {
		t.Fatalf("old transfer appears in new folder: %+v", files)
	}
	part := filepath.Join(stateDir, fmt.Sprintf("%s-%d.part", hash, len(data)))
	if saved, err := os.ReadFile(filepath.Join(old, part)); err != nil || !bytes.Equal(saved, data[:1<<20]) {
		t.Fatalf("wrong partial data in original folder: %d bytes, %v", len(saved), err)
	}
	if _, err := os.Stat(filepath.Join(next, part)); !os.IsNotExist(err) {
		t.Fatal("partial file followed the user to the new destination")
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
	path := "upload?hash=" + hash + "&size=3&offset=0&name=a.jpg"
	post("pair", "wrong", "", 401, "")
	post("check", "wrong", meta("a.jpg"), 401, "")
	post(path, "wrong", "abc", 401, "")
	for _, name := range []string{"../a.jpg", "..\\a.jpg", "a.jpg.exe", "a:stream.jpg", ".a.jpg"} {
		post("check", s.token, meta(name), 400, "")
	}
	post(path, s.token, "ab", 422, "Incomplete")
	post("upload?hash="+hash+"&size=3&offset=0&name=..%2Fa.mov", s.token, "abc", 400, "Unsupported")
	post(path, s.token, "abcd", 422, "")
	post(path, s.token, "xyz", 200, "corrupt")
	if _, err := os.Stat(filepath.Join(dir, undated, "a.jpg")); !os.IsNotExist(err) {
		t.Fatal("unverified file published")
	}
	post("check", s.token, meta("a.jpg"), 200, "upload")
	post(path, s.token, "abc", 200, "saved")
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
	block := make([]byte, testBlock)
	sum := sha256.New()
	for pos := 0; pos < size; pos += testBlock {
		block[0] = byte(pos / testBlock)
		sum.Write(block[:min(testBlock, size-pos)])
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
	// One HTTP body, provided gradually to check both live progress and finalization.
	body, writer := io.Pipe()
	defer writer.Close()
	endpoint := fmt.Sprintf("/api/upload?hash=%s&size=%d&offset=0&name=%s", hash, size, name)
	req := httptest.NewRequest("POST", endpoint, body)
	req.ContentLength = size
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("X-Rollsend-Destination", s.version)
	req.Header.Set("X-Rollsend-Batch", string(summary))
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer body.Close()
		h.ServeHTTP(w, req)
	}()
	for pos := 0; pos < size; pos += testBlock {
		block[0] = byte(pos / testBlock)
		if _, err := writer.Write(block[:min(testBlock, size-pos)]); err != nil {
			t.Fatal(err)
		}
		if pos > 0 && pos+testBlock < size {
			files := desktopProgress(t, desk)
			if len(files) != 1 || files[0].Received < int64(pos) || files[0].Received > int64(pos+testBlock) || files[0].Status != "upload" || files[0].Name != name || files[0].Batch == nil || *files[0].Batch != batch {
				t.Fatalf("progress after %d bytes: %+v", pos+testBlock, files)
			}
		}
	}
	writer.Close()
	<-done
	var result reply
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Status != "saved" || result.Offset != size || result.Name != relative {
		t.Fatalf("upload: %d %s", w.Code, w.Body)
	}
	files := desktopProgress(t, desk)
	if len(files) != 1 || files[0].Status != "saved" || files[0].Path != relative || files[0].Received != size || files[0].Batch == nil || *files[0].Batch != batch {
		t.Fatalf("final progress: %+v", files)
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
