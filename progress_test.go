package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestTransferSpeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var log transferLog
		m := media{Name: "video.mov", Size: 100 * testBlock}
		update := func(status string, offset int64) float64 {
			log.update("video", m, reply{Status: status, Offset: offset})
			files, _ := log.snapshot()
			return files[0].BytesPerSecond
		}
		check := func(status string, offset int64, want float64) {
			t.Helper()
			if got := update(status, offset); got != want {
				t.Fatalf("%s at %d: got %v B/s, want %v", status, offset, got, want)
			}
		}

		check("preparing", 0, 0)
		time.Sleep(time.Minute)
		check("checking", 0, 0)
		check("upload", 0, 0)
		time.Sleep(500 * time.Millisecond)
		check("upload", testBlock, 2*testBlock)
		time.Sleep(2 * time.Second)
		if rate := update("upload", 2*testBlock); rate <= testBlock/2 || rate >= 2*testBlock {
			t.Fatalf("rate should move toward the slower sample, got %v B/s", rate)
		}

		// A fresh resume check supplies an offset without transferring those bytes.
		time.Sleep(time.Minute)
		check("checking", 0, 0)
		check("upload", 80*testBlock, 0)
		time.Sleep(time.Second)
		check("upload", 81*testBlock, testBlock)
		check("verifying", m.Size, 0)
		check("saved", m.Size, 0)
	})
}
