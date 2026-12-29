package main

import (
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/bep/imagemeta"
)

const undated = "Unknown Date"
const monthLayout = "2006/01 - January"

var photoFormats = map[string]imagemeta.ImageFormat{
	".jpg": imagemeta.JPEG, ".jpeg": imagemeta.JPEG, ".jfif": imagemeta.JPEG,
	".heic": imagemeta.HEIF, ".heif": imagemeta.HEIF, ".avif": imagemeta.AVIF,
	".tiff": imagemeta.TIFF, ".tif": imagemeta.TIFF, ".png": imagemeta.PNG,
	".webp": imagemeta.WebP, ".dng": imagemeta.DNG, ".cr2": imagemeta.CR2,
	".nef": imagemeta.NEF, ".arw": imagemeta.ARW,
}

// Match conventional camera and screenshot names, not arbitrary digits in a title.
var cameraName = regexp.MustCompile(`(?i)^(?:(?:IMG|VID|PXL|MVIMG|DSC|Screenshot|Screen[ _-]?Recording|Photo|Video)[ _-]+)?((?:19|20)[0-9]{2})[-_.]?([01][0-9])[-_.]?([0-3][0-9])(?:[^0-9]|$)`)

func captureFolder(r io.ReaderAt, m media) string {
	ext := strings.ToLower(filepath.Ext(m.Name))
	var date time.Time
	if format, ok := photoFormats[ext]; ok {
		date = photoDate(io.NewSectionReader(r, 0, m.Size), format)
	} else {
		switch ext {
		case ".mov", ".mp4", ".m4v", ".3gp", ".3g2":
			date = movieDate(r, m.Size, m.TimeZone)
		}
	}
	if date.IsZero() {
		if parts := cameraName.FindStringSubmatch(m.Name); parts != nil {
			date = recordedDate(strings.Join(parts[1:], "-"))
		}
	}
	if date.IsZero() {
		return undated
	}
	return date.Format(monthLayout)
}

// Use the recorded calendar date. Converting an offset-bearing timestamp to the
// PC's timezone could move a midnight photo to the previous month.
func recordedDate(text string) time.Time {
	text = strings.Trim(strings.TrimSpace(text), "\x00")
	if len(text) < 10 {
		return time.Time{}
	}
	switch text[4] {
	case ':', '-':
		text = strings.ReplaceAll(text[:10], ":", "-")
	default:
		return time.Time{}
	}
	d, err := time.Parse("2006-01-02", text)
	if err != nil || d.Year() < 1800 || d.Year() > time.Now().Year()+1 {
		return time.Time{}
	}
	return d
}

func photoDate(r io.ReadSeeker, format imagemeta.ImageFormat) time.Time {
	var original, created time.Time
	// Metadata is optional. Retain any valid tags even if a later field is malformed.
	_, _ = imagemeta.Decode(imagemeta.Options{
		R: r, ImageFormat: format, Timeout: 2 * time.Second,
		HandleTag: func(tag imagemeta.TagInfo) error {
			value, ok := tag.Value.(string)
			if !ok {
				return nil
			}
			switch tag.Tag {
			case "DateTimeOriginal":
				if d := recordedDate(value); !d.IsZero() {
					original = d
					if tag.Source == imagemeta.EXIF {
						return imagemeta.ErrStopWalking
					}
				}
			case "DateCreated", "CreateDate":
				if created.IsZero() {
					created = recordedDate(value)
				}
			}
			return nil
		},
	})
	if !original.IsZero() {
		return original
	}
	return created
}
