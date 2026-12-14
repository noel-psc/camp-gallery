package media

import (
	"path/filepath"
	"strings"
)

func Extension(name string) string { return strings.ToLower(filepath.Ext(name)) }

func Kind(ext string) string {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".webp":
		return "image"
	case ".mp4", ".mov", ".webm":
		return "video"
	case ".docx":
		return "doc"
	default:
		return ""
	}
}
