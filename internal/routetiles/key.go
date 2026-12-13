// Package routetiles maps validated route filenames to immutable object keys.
package routetiles

import "strings"

func Key(name string) string {
	if strings.HasSuffix(name, ".webp") {
		return "tiles/route-v1/surface-2025-geo/" + name
	}
	return "tiles/route-v1/" + name
}
