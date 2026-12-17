package app

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"sweet-camp/web"
)

func TestStaticAssetEncoding(t *testing.T) {
	s := newTestSite(t)
	for name, mime := range map[string]string{
		"vendor/map-terrain.bin":      "octet-stream",
		"collaborative-map-three.mjs": "javascript",
		"dist/route.js":               "javascript",
		"route.css":                   "text/css",
		"vendor/map-region.geo.json":  "application/json",
		"vendor/map-normal.webp":      "image/webp",
	} {
		t.Run(name, func(t *testing.T) {
			original, err := web.Files.ReadFile("static/" + name)
			if err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				accept, part string
				gzip         bool
			}{
				{"br, gzip", "", true}, {"GZIP; q=0.7", "", true},
				{"br, gzip;q=0", "", false}, {"", "", false}, {"gzip", "bytes=1-7", false},
			} {
				r := httptest.NewRequest("GET", "/static/"+name+"?v=1", nil)
				r.Header.Set("Accept-Encoding", tc.accept)
				r.Header.Set("Range", tc.part)
				w := httptest.NewRecorder()
				s.app.ServeHTTP(w, r)
				h := w.Header()
				if !strings.Contains(h.Get("Content-Type"), mime) || !strings.Contains(h.Get("Cache-Control"), "immutable") {
					t.Fatalf("lost MIME type or cache policy: %v", h)
				}
				if mime != "image/webp" && h.Get("Vary") != "Accept-Encoding" {
					t.Fatal("cache must distinguish encodings")
				}
				body := w.Body.Bytes()
				if tc.gzip && mime != "image/webp" {
					if h.Get("Content-Encoding") != "gzip" || len(body) >= len(original) {
						t.Fatalf("expected smaller compressed response for %q", tc.accept)
					}
					reader, err := gzip.NewReader(w.Body)
					if err != nil {
						t.Fatal(err)
					}
					body, err = io.ReadAll(reader)
					reader.Close()
					if err != nil {
						t.Fatal(err)
					}
				} else if h.Get("Content-Encoding") != "" {
					t.Fatalf("unexpected encoding for %q %q", tc.accept, tc.part)
				}
				want, status := original, 200
				if tc.part != "" {
					want, status = original[1:8], 206
				}
				if w.Code != status || !bytes.Equal(body, want) {
					t.Fatalf("wrong response for %q %q: status %d, size %d", tc.accept, tc.part, w.Code, len(body))
				}
			}
		})
	}
}
