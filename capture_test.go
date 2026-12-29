package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bep/imagemeta"
)

func datedJPEG(t *testing.T, date time.Time) []byte {
	t.Helper()
	var plain, out bytes.Buffer
	if err := jpeg.Encode(&plain, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if err := imagemeta.Write(imagemeta.WriteOptions{
		R: &plain, W: &out, ImageFormat: imagemeta.JPEG, Meta: imagemeta.Meta{Date: date},
	}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func atom(key string, parts ...[]byte) []byte {
	data := bytes.Join(parts, nil)
	header := binary.BigEndian.AppendUint32(nil, uint32(8+len(data)))
	return append(append(header, key...), data...)
}

func TestCaptureDates(t *testing.T) {
	// The recorded date is in April, while UTC is still in March.
	date := time.Date(2024, 4, 1, 0, 12, 0, 0, time.FixedZone("IST", 19800))
	epoch := uint64(date.Unix() + 2082844800)
	header := atom("mvhd", binary.BigEndian.AppendUint32(make([]byte, 4), uint32(epoch)))
	wide := atom("mvhd", binary.BigEndian.AppendUint64([]byte{1, 0, 0, 0}, epoch))
	keys := atom("keys", binary.BigEndian.AppendUint32(make([]byte, 4), 2),
		atom("mdta", []byte("com.apple.quicktime.model")),
		atom("mdta", []byte("com.apple.quicktime.creationdate")))
	items := atom("ilst", atom("\x00\x00\x00\x02", atom("data", make([]byte, 8), []byte("2021-01-01T00:13:03+0530"))))
	for _, tt := range []struct {
		name         string
		data         []byte
		zone, folder string
	}{
		{"IMG_20230101_101010.JPG", datedJPEG(t, date), "UTC", "2024/04 - April"},
		{"video.mp4", atom("moov", header), "Asia/Kolkata", "2024/04 - April"},
		{"clip.m4v", atom("moov", wide), "UTC", "2024/03 - March"},
		{"IMG_1234.MOV", atom("moov", header, atom("meta", keys, items)), "UTC", "2021/01 - January"},
		{"video.mov", atom("moov", atom("udta", atom("meta", make([]byte, 4), keys, items))), "UTC", "2021/01 - January"},
		{"PXL_20240229_123456789.jpg", nil, "", "2024/02 - February"},
		{"Screenshot_2020-12-31_193312.png", nil, "", "2020/12 - December"},
		{"VID-20230710-WA0012.mp4", atom("moov", atom("mvhd", make([]byte, 12))), "", "2023/07 - July"},
		{"IMG_20230229_110233.jpg", nil, "", undated},
		{"IMG_0001.HEIC", []byte("no metadata"), "", undated},
		{"clip.mov", []byte("\x00\x00\x00\x01moov\xff\xff\xff\xff\xff\xff\xff\xff"), "", undated},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := captureFolder(bytes.NewReader(tt.data), media{Name: tt.name, Size: int64(len(tt.data)), TimeZone: tt.zone})
			if got != tt.folder {
				t.Fatalf("got %q, want %q", got, tt.folder)
			}
			if !savedPath(got + "/" + tt.name) {
				t.Fatalf("cannot read back %s", got)
			}
		})
	}
}

func TestCaptureIndex(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	save := func(name string, year int) reply {
		t.Helper()
		data := datedJPEG(t, time.Date(year, 3, 22, 1, 2, 3, 0, time.UTC))
		m := media{Name: name, Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
		part := filepath.Join(stateDir, "test.part")
		if err := root.WriteFile(part, data, 0600); err != nil {
			t.Fatal(err)
		}
		result, err := check(root, m, part)
		if err != nil {
			t.Fatal(err)
		}
		b, err := root.ReadFile(filepath.FromSlash(result.Name))
		if err != nil || !bytes.Equal(data, b) {
			t.Fatal("original bytes missing")
		}
		return result
	}
	// The same filename can already exist in a month's directory.
	month := "2023/03 - March/"
	if err := root.MkdirAll(month, 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(month+"IMG_0001.jpg", []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	a := save("IMG_0001.jpg", 2023)
	if a.Name != month+"IMG_0001 (1).jpg" || a.Status != "saved" {
		t.Fatal(a)
	}
	if b := save("renamed.jpg", 2023); b.Status != "duplicate" || b.Name != a.Name {
		t.Fatal(b)
	}
	if c := save("IMG_0001.jpg", 2024); c.Name != "2024/03 - March/IMG_0001.jpg" {
		t.Fatal(c)
	}
	if b, _ := root.ReadFile(month + "IMG_0001.jpg"); string(b) != "existing" {
		t.Fatal("overwrote existing file")
	}
}

func TestLegacyIndex(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.Mkdir(stateDir, 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("earlier transfer")
	m := media{Name: "IMG_20211201.jpg", Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Size: int64(len(data))}
	if err = root.WriteFile("old.jpg", data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = root.WriteFile(filepath.Join(stateDir, m.Hash+".name"), []byte("old.jpg"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := check(root, m, filepath.Join(stateDir, "missing.part"))
	if err != nil || got.Status != "duplicate" || got.Name != "old.jpg" {
		t.Fatal(got, err)
	}
	for _, path := range []string{"../old.jpg", "2020/../old.jpg", "2024/02 - March/a.jpg", "Unknown Date/../a.jpg", "2020/11 - November/secret.exe"} {
		if savedPath(path) {
			t.Fatalf("accepted %s", path)
		}
	}
}
