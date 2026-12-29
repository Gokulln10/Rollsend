package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestStreamingVerification(t *testing.T) {
	s := receiver{token: token()}
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(s.handler())
	defer server.Close()
	data := bytes.Repeat([]byte{42}, (2<<20)+73)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	m := media{Name: "video.mov", Size: int64(len(data)), Sample: strings.Repeat("a", 64)}
	type message struct {
		reply
		Code  int
		Error string
	}
	read := func(c *websocket.Conn) message {
		t.Helper()
		var msg message
		if err := c.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		return msg
	}
	open := func(auth, version string, offset int64, code int) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/stream", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if err := c.WriteJSON(map[string]any{
			"Token": auth, "Destination": version, "Transfer": "current",
			"Name": m.Name, "Size": m.Size, "Offset": offset, "Sample": m.Sample,
		}); err != nil {
			t.Fatal(err)
		}
		if got := read(c); got.Code != code || code == 0 && got.Status != "ready" {
			t.Fatalf("open: %+v", got)
		}
		return c
	}
	send := func(c *websocket.Conn, kind int, data []byte) {
		t.Helper()
		if err := c.WriteMessage(kind, data); err != nil {
			t.Fatal(err)
		}
	}
	probe := func(hash string, want string, offset int64) {
		t.Helper()
		meta := m
		meta.Hash = hash
		got, status, msg := s.transfer(meta, "current", s.version, false, nil)
		if status != 0 || got.Status != want || got.Offset != offset {
			t.Fatalf("probe: %+v %d %s", got, status, msg)
		}
	}
	open("invalid", s.version, 0, 401)
	open(s.token, "stale", 0, 412)
	open(s.token, s.version, 1, 409)
	probe("", "upload", 0)

	// An early text message interrupts the body at an arbitrary byte.
	const cut = 235173
	c := open(s.token, s.version, 0, 0)
	send(c, websocket.BinaryMessage, data[:cut])
	send(c, websocket.TextMessage, []byte(sum))
	if got := read(c); got.Code != 422 {
		t.Fatal(got)
	}
	probe("", "upload", cut)
	c = open(s.token, s.version, cut, 0)
	send(c, websocket.BinaryMessage, data[cut:1<<20])
	send(c, websocket.BinaryMessage, data[1<<20:2<<20])
	send(c, websocket.BinaryMessage, data[2<<20:])
	send(c, websocket.TextMessage, []byte("missing"))
	if got := read(c); got.Code != 422 {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(s.folder, undated, m.Name)); !os.IsNotExist(err) {
		t.Fatal("published before checksum")
	}
	probe("", "candidate", 0)
	probe(strings.Repeat("b", 64), "corrupt", 0)
	probe("", "upload", 0)

	c = open(s.token, s.version, 0, 0)
	for pos := 0; pos < len(data); pos += 1 << 20 {
		send(c, websocket.BinaryMessage, data[pos:min(pos+1<<20, len(data))])
	}
	send(c, websocket.TextMessage, []byte(sum))
	if got := read(c); got.Status != "saved" || got.Offset != m.Size {
		t.Fatal(got)
	}
	// Reload the on-disk hints. Even the same size and samples are insufficient.
	s.mu.Lock()
	s.index = nil
	s.mu.Unlock()
	probe("", "candidate", 0)
	probe(strings.Repeat("c", 64), "upload", 0)
	probe(sum, "duplicate", m.Size)
	if err := os.WriteFile(filepath.Join(s.folder, undated, m.Name), bytes.Repeat([]byte{43}, len(data)), 0600); err != nil {
		t.Fatal(err)
	}
	probe(sum, "upload", 0)
}

func TestQuickLegacyLookup(t *testing.T) {
	s := receiver{token: token()}
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	data := []byte("legacy backup")
	m := media{Name: "renamed.jpg", Size: int64(len(data)), Sample: strings.Repeat("a", 64)}
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(s.folder, name), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	probe := func(meta media, want string, offset int64) {
		t.Helper()
		got, status, msg := s.transfer(meta, "legacy", s.version, false, nil)
		if status != 0 || got.Status != want || got.Offset != offset {
			t.Fatalf("probe: %+v %d %s", got, status, msg)
		}
	}
	write("old.jpg", data)
	write(filepath.Join(stateDir, hash+".name"), []byte("old.jpg"))
	probe(m, "candidate", 0)
	m.Hash = hash
	probe(m, "duplicate", m.Size)
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	probe(m, "upload", 0)
	if err := s.setFolder(t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	write(legacyPart(m), data[:4])
	m.Hash = ""
	probe(m, "candidate", 0)
	m.Hash = hash
	probe(m, "upload", 4)
}
