package app

import (
	"net/http"
	"strings"
)

// Keep previously distributed URLs functional. Do not emit legacy paths on new pages.
func currentPath(path string) string {
	switch {
	case path == "/honglian":
		return "/collaborative"
	case path == "/admin/hl" || strings.HasPrefix(path, "/admin/hl/"):
		return "/admin/collaborative" + path[len("/admin/hl"):]
	case strings.HasPrefix(path, "/hl-tiles/"):
		return "/collaborative-tiles/" + path[len("/hl-tiles/"):]
	case path == "/static/hl-route-v1.json":
		return "/static/map-route-v1.json"
	case strings.HasPrefix(path, "/static/vendor/hl-"):
		return "/static/vendor/map-" + path[len("/static/vendor/hl-"):]
	case strings.HasPrefix(path, "/static/hl-") || path == "/static/hl.css":
		return "/static/collaborative" + path[len("/static/hl"):]
	}
	return path
}
func redirectLegacy(w http.ResponseWriter, r *http.Request) bool {
	dst := currentPath(r.URL.Path)
	if dst == r.URL.Path {
		return false
	}
	u := *r.URL
	u.Path = dst
	u.RawPath = ""
	http.Redirect(w, r, u.RequestURI(), http.StatusPermanentRedirect)
	return true
}
