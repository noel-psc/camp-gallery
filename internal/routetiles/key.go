// Package routetiles maps validated route filenames to immutable object keys.
package routetiles

import (
	"os"
	"strings"
)

// An existing map can retain its object keys while new installations use a shared course prefix.
func Bucket() string {
	if value := os.Getenv("MAP_OSS_BUCKET"); value != "" {
		return value
	}
	return "noel-camp-maps"
}
func Origin() string {
	if value := os.Getenv("MAP_OSS_DOMAIN"); value != "" {
		return "https://" + value
	}
	return "https://maps.noel-psc.cn"
}
func Prefix() string {
	if value := strings.Trim(os.Getenv("MAP_OSS_PREFIX"), "/"); value != "" {
		return value + "/"
	}
	return ""
}

func Key(name string) string {
	if strings.HasSuffix(name, ".webp") {
		return Prefix() + "tiles/route-v1/surface-2025-geo-50m/" + name
	}
	return Prefix() + "tiles/route-v1/" + name
}
