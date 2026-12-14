package app

import (
	"bytes"
	"fmt"
	"net/http"

	"sweet-camp/internal/individual"
)

func humanBytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

type stagedWork struct {
	individual.Work
	Path, Hash string
}

func acceptedHeader(ext string, header []byte) bool {
	typ := http.DetectContentType(header)
	switch ext {
	case ".jpg", ".jpeg":
		return typ == "image/jpeg"
	case ".png":
		return typ == "image/png"
	case ".gif":
		return typ == "image/gif"
	case ".webp":
		return typ == "image/webp"
	case ".mp4":
		return len(header) >= 12 && string(header[4:8]) == "ftyp"
	case ".mov":
		if len(header) < 8 {
			return false
		}
		switch string(header[4:8]) {
		case "ftyp", "moov", "mdat", "wide", "free":
			return true
		}
	case ".webm":
		return len(header) > 4 && bytes.Equal(header[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) && bytes.Contains(header, []byte("webm"))
	case ".docx":
		return len(header) >= 4 && bytes.Equal(header[:4], []byte{'P', 'K', 3, 4})
	}
	return false
}

const maxPersonalFiles = 100

var personalFormats = []string{".jpg", ".jpeg", ".png", ".gif", ".webp", ".mp4", ".mov", ".webm", ".docx"}

func allowedExtension(ext string) bool {
	for _, format := range personalFormats {
		if ext == format {
			return true
		}
	}
	return false
}
