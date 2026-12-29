package main

import (
	"encoding/binary"
	"io"
	"iter"
	"time"
	_ "time/tzdata" // Resolve the phone's IANA time zone on Windows.
)

// Walk just the QuickTime/MP4 metadata boxes. Videos can have many gigabytes
// of media before the movie header. Skip those bytes by offset, not by reading.
type movieBox struct {
	r           io.ReaderAt
	start, size int64
	budget      *int
}

func (b movieBox) read(offset int64, p []byte) bool {
	if offset < 0 || offset > b.size-int64(len(p)) {
		return false
	}
	_, err := b.r.ReadAt(p, b.start+offset)
	return err == nil
}

func (b movieBox) children(offset int64) iter.Seq2[string, movieBox] {
	return func(yield func(string, movieBox) bool) {
		var head [8]byte
		for *b.budget > 0 && b.read(offset, head[:]) {
			*b.budget -= 1
			kind := string(head[4:])
			size := int64(binary.BigEndian.Uint32(head[:]))
			header := int64(8)
			switch size {
			case 0:
				size = b.size - offset
			case 1:
				if !b.read(offset+8, head[:]) {
					return
				}
				size = int64(binary.BigEndian.Uint64(head[:]))
				header = 16
			}
			if size < header || size > b.size-offset {
				return
			}
			child := movieBox{b.r, b.start + offset + header, size - header, b.budget}
			if !yield(kind, child) {
				return
			}
			offset += size
		}
	}
}

func (b movieBox) text(offset int64) string {
	var buf [128]byte
	n := min(b.size-offset, int64(len(buf)))
	if n <= 0 || !b.read(offset, buf[:n]) {
		return ""
	}
	return string(buf[:n])
}

func movieDate(r io.ReaderAt, size int64, zone string) time.Time {
	budget := 8192
	root := movieBox{r, 0, size, &budget}
	var header time.Time
	for kind, moov := range root.children(0) {
		if kind != "moov" {
			continue
		}
		for tag, box := range moov.children(0) {
			switch tag {
			case "mvhd":
				header = box.creationTime(zone)
			case "meta":
				if d := box.quickTimeDate(); !d.IsZero() {
					return d
				}
			case "udta":
				for key, entry := range box.children(0) {
					var d time.Time
					switch key {
					case "meta":
						d = entry.quickTimeDate()
					case "\xa9day":
						d = recordedDate(entry.text(4))
					}
					if !d.IsZero() {
						return d
					}
				}
			}
		}
		break
	}
	return header
}

// iPhones store the original local timestamp separately from mvhd. Match
// the one-based key index, since other metadata can contain unrelated dates.
func (b movieBox) quickTimeDate() time.Time {
	var first [4]byte
	if !b.read(0, first[:]) {
		return time.Time{}
	}
	var offset int64
	// ISO meta starts with version and flags. QuickTime meta starts with a child box.
	if first == [4]byte{} {
		offset = 4
	}
	var items movieBox
	var dateKey string
	for tag, box := range b.children(offset) {
		switch tag {
		case "keys":
			var index uint32
			for namespace, key := range box.children(8) {
				index++
				if namespace == "mdta" && key.text(0) == "com.apple.quicktime.creationdate" {
					dateKey = string(binary.BigEndian.AppendUint32(nil, index))
					break
				}
			}
		case "ilst":
			items = box
		}
	}
	if items.r == nil {
		return time.Time{}
	}
	for key, item := range items.children(0) {
		if key != dateKey && key != "\xa9day" {
			continue
		}
		for kind, data := range item.children(0) {
			if kind == "data" {
				if d := recordedDate(data.text(8)); !d.IsZero() {
					return d
				}
			}
		}
	}
	return time.Time{}
}

func (b movieBox) creationTime(zone string) time.Time {
	var fields [12]byte
	if !b.read(0, fields[:8]) {
		return time.Time{}
	}
	seconds := uint64(binary.BigEndian.Uint32(fields[4:]))
	switch fields[0] {
	case 0:
	case 1:
		if !b.read(0, fields[:]) {
			return time.Time{}
		}
		seconds = binary.BigEndian.Uint64(fields[4:])
	default:
		return time.Time{}
	}
	const unixEpoch = 2082844800 // seconds from 1904-01-01 to 1970-01-01
	if seconds <= unixEpoch || seconds > uint64(time.Now().AddDate(1, 0, 0).Unix()+unixEpoch) {
		return time.Time{}
	}
	d := time.Unix(int64(seconds)-unixEpoch, 0).UTC()
	if zone != "" && zone != "Local" && len(zone) <= 100 {
		if loc, err := time.LoadLocation(zone); err == nil {
			return d.In(loc)
		}
	}
	return d
}
