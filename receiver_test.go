package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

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
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var result reply
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Offset != int64(pos+n) {
			t.Fatalf("offset %d: %d %s", pos, w.Code, w.Body)
		}
		if pos+n == size && (result.Status != "saved" || result.Name != relative) {
			t.Fatal(result)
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
