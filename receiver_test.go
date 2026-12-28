package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestValidation(t *testing.T) {
	dir := t.TempDir()
	s := receiver{folder: dir, state: filepath.Join(dir, ".rollsend"), token: token()}
	if err := os.Mkdir(s.state, 0700); err != nil {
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
	post(path, s.token, "ab", 400, "")
	post(path, s.token, "xyz", 200, "upload")
	post(path, s.token, "abc", 409, "")
	post("check", s.token, meta("a.jpg"), 200, "corrupt")
	if _, err := os.Stat(filepath.Join(dir, "a.jpg")); !os.IsNotExist(err) {
		t.Fatal("unverified file published")
	}
	post(path, s.token, "abc", 200, "upload")
	post("check", s.token, meta("a.jpg"), 200, "saved")
	post("check", s.token, meta("b.jpg"), 200, "duplicate")
	if err := os.WriteFile(filepath.Join(dir, "a.jpg"), []byte("123"), 0600); err != nil {
		t.Fatal(err)
	}
	post("check", s.token, meta("a.jpg"), 200, "upload")
}
