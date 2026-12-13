package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func TestHLTileMapPolicy(t *testing.T) {
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("HL_OSS_TILES", enabled)
		s := newTestSite(t)
		entry := httptest.NewRecorder()
		s.app.ServeHTTP(entry, httptest.NewRequest("GET", "/honglian", nil))
		if entry.Code != http.StatusSeeOther {
			t.Fatalf("map entry: %d", entry.Code)
		}
		for _, path := range []string{entry.Header().Get("Location"), "/"} {
			page := httptest.NewRecorder()
			s.app.ServeHTTP(page, httptest.NewRequest("GET", path, nil))
			allowed := strings.Contains(page.Header().Get("Content-Security-Policy"), "connect-src 'self' https://maps.noel-psc.cn")
			want := enabled == "1" && path != "/"
			if page.Code != 200 || allowed != want || strings.Contains(page.Body.String(), `data-oss-tiles="1"`) != want {
				t.Fatalf("map=%t enabled=%s: status=%d allowed=%t", path != "/", enabled, page.Code, allowed)
			}
		}
	}
}
func TestHLTileRedirect(t *testing.T) {
	signer := tilesWithProvider(credentials.NewStaticCredentialsProvider("test", "test", "temporary"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hl-tiles/{file}", signer.serve)
	for _, file := range []string{"1.bin", "10.webp", "0.bin", "11.webp", "1.png", "other.bin", "1%2F2.bin"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/hl-tiles/"+file, nil))
		if file != "1.bin" && file != "10.webp" {
			if w.Code != 404 || w.Header().Get("Location") != "" {
				t.Errorf("unexpected redirect for %s", file)
			}
			continue
		}
		u, err := w.Result().Location()
		if err != nil || w.Code != 302 || u.Host != "maps.noel-psc.cn" || u.Scheme != "https" || u.Path != "/tiles/stations-v1/"+file || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("invalid tile redirect for %s: status %d", file, w.Code)
		}
		if u.Query().Get("x-oss-signature") == "" || u.Query().Get("x-oss-expires") != "300" {
			t.Fatal("expected temporary OSS V4 signature")
		}
	}
}
