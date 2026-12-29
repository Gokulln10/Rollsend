package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestImportFromSharedInbox(t *testing.T) {
	s := receiver{token: token()}
	dest, inbox := t.TempDir(), t.TempDir()
	if err := s.setFolder(dest, ""); err != nil {
		t.Fatal(err)
	}
	version := s.version
	desk := s.desktop("/pc", []string{"http://192.168.1.2:8080/#pair"}, "", dest, "", func(context.Context, string) (string, error) { return inbox, nil })
	post := func(server http.Handler, endpoint, folder, ver, origin string, status int) string {
		t.Helper()
		values := url.Values{"folder": {folder}, "version": {ver}, "zone": {"Asia/Kolkata"}}
		r := httptest.NewRequest("POST", "/pc/"+endpoint, strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		server.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %d: %s", endpoint, w.Code, w.Body)
		}
		return w.Body.String()
	}
	for _, endpoint := range []string{"import", "stop-import", "inbox"} {
		post(s.handler(), endpoint, inbox, version, "", 405)
		post(desk, endpoint, inbox, version, "http://other.invalid", 403)
	}
	var picked string
	if json.Unmarshal([]byte(post(desk, "inbox", "", "", "", 200)), &picked) != nil || picked != inbox || s.version != version || s.folder != dest {
		t.Fatal("browsing the inbox must not switch the backup")
	}
	post(desk, "import", inbox, "old", "", 412)
	for _, folder := range []string{"", "relative", dest, filepath.Dir(dest), filepath.Join(dest, stateDir), filepath.Join(inbox, "missing")} {
		post(desk, "import", folder, version, "", 400)
	}
	// A real copy must be independent of future edits in the shared folder.
	write := func(path string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	date := time.Date(2024, 4, 1, 0, 12, 0, 0, time.FixedZone("IST", 19800))
	photo := datedJPEG(t, date)
	header := atom("mvhd", binary.BigEndian.AppendUint32(make([]byte, 4), uint32(date.Unix()+2082844800)))
	movie := atom("moov", header)
	movie = append(movie, atom("mdat", bytes.Repeat([]byte{97}, 2<<20))...)
	other := append(bytes.Clone(movie), 1)
	write(filepath.Join(inbox, "IMG_0012.JPG"), photo)
	write(filepath.Join(inbox, "IMG_0012.MOV"), movie)
	write(filepath.Join(inbox, "batch 2", "IMG_0012.MOV"), other)
	write(filepath.Join(inbox, "batch 2", "duplicate.MOV"), movie)
	write(filepath.Join(inbox, "ignored.txt"), []byte("ignore"))
	write(filepath.Join(inbox, "empty.HEIC"), nil)
	write(filepath.Join(inbox, ".hidden", "omit.JPG"), photo)
	// Exercise recovery, including a mismatched partial on the first try.
	for i, b := range [][]byte{movie, other} {
		m := media{Hash: fmt.Sprintf("%x", sha256.Sum256(b)), Size: int64(len(b))}
		prefix := bytes.Clone(b[:1000])
		prefix[200] ^= byte(i)
		write(filepath.Join(dest, legacyPart(m)), prefix)
	}
	run := func() importReport {
		t.Helper()
		post(desk, "import", inbox, version, "", 202)
		until := time.Now().Add(15 * time.Second)
		for time.Now().Before(until) {
			w := httptest.NewRecorder()
			desk.ServeHTTP(w, httptest.NewRequest("GET", "/pc/import", nil))
			var report importReport
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil {
				t.Fatal(w.Body.String())
			}
			if !report.Running {
				return report
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("inbox timed out")
		return importReport{}
	}
	report := run()
	if report.Total != 5 || report.Saved != 3 || report.Skipped != 1 || report.Ignored != 1 || report.Failed != 1 || len(report.Errors) != 1 || !strings.Contains(report.Errors[0], "empty.HEIC") {
		t.Fatalf("unexpected inbox summary: %+v", report)
	}
	report = run()
	if report.Saved != 0 || report.Skipped != 4 || report.Failed != 1 {
		t.Fatal(report)
	}
	for _, tr := range desktopProgress(t, desk) {
		if !tr.Local {
			t.Fatal("import should be labelled on the dashboard")
		}
	}
	// A later phone upload can find the full-hash record from the local import.
	m := media{Name: "renamed.mov", Size: int64(len(movie)), Sample: strings.Repeat("7", 64)}
	if out, _, _ := s.transfer(m, token(), version, false, nil); out.Status != "candidate" {
		t.Fatal(out)
	}
	m.Hash = fmt.Sprintf("%x", sha256.Sum256(movie))
	if out, _, _ := s.transfer(m, token(), version, false, nil); out.Status != "duplicate" {
		t.Fatal(out)
	}
	for name, data := range map[string][]byte{"IMG_0012.JPG": photo, "IMG_0012.MOV": movie, "IMG_0012 (1).MOV": other} {
		src := filepath.Join(inbox, name)
		if name == "IMG_0012 (1).MOV" {
			src = filepath.Join(inbox, "batch 2", "IMG_0012.MOV")
		}
		if b, err := os.ReadFile(src); err != nil || !bytes.Equal(b, data) {
			t.Fatal("inbox changed", src, err)
		}
		write(src, []byte("inbox changed later"))
		b, err := os.ReadFile(filepath.Join(dest, "2024", "04 - April", name))
		if err != nil || !bytes.Equal(data, b) {
			t.Fatal("wrong backup", name, err)
		}
	}
}

func TestImportStopAndFolderChange(t *testing.T) {
	s := receiver{token: token()}
	inbox := t.TempDir()
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	version := s.version
	if err := os.WriteFile(filepath.Join(inbox, "picture.jpg"), []byte("photo"), 0600); err != nil {
		t.Fatal(err)
	}
	job := inboxJob{report: importReport{Running: true, Stopping: true}}
	root, err := openInbox(inbox, s.folder)
	if err != nil {
		t.Fatal(err)
	}
	job.run(&s, root, version, "UTC")
	if job.report.Running || job.report.Saved != 0 || job.report.Message != "Import stopped" {
		t.Fatal(job.report)
	}
	root, err = openInbox(inbox, s.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	_, code, err := s.importFile(root, "picture.jpg", version, "UTC")
	if code != 412 || err == nil {
		t.Fatal(code, err)
	}
	if files, _ := s.progress.snapshot(); len(files) != 0 {
		t.Fatal("stale progress")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(s.folder, filepath.Join(inbox, "alias")); err != nil {
			t.Fatal(err)
		}
		if _, err := openInbox(filepath.Join(inbox, "alias"), s.folder); err == nil {
			t.Fatal("accepted backup alias")
		}
	}
}

func TestImportRefusesActiveWindowsWriter(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows sharing modes")
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	file, err := root.Create("busy.mov")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.Write([]byte("partial video")); err != nil {
		t.Fatal(err)
	}
	if f, err := openOriginal(root, "busy.mov"); err == nil {
		f.Close()
		t.Fatal("read from an incomplete SMB export")
	}
}
