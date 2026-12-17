package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func TestCollaborativeTileMapPolicy(t *testing.T) {
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("COLLABORATIVE_OSS_TILES", enabled)
		s := newTestSite(t)
		entry := httptest.NewRecorder()
		s.app.ServeHTTP(entry, httptest.NewRequest("GET", "/collaborative", nil))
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

func routeTestMux(t *testing.T) *http.ServeMux {
	t.Helper()
	s := tilesWithProvider(credentials.NewStaticCredentialsProvider("test", "test", "temporary"))
	if err := s.enableRoute(); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collaborative-tiles/route-v1/{tile...}", s.serve)
	return mux
}

func TestCollaborativeRouteTileCoverage(t *testing.T) {
	t.Setenv("COLLABORATIVE_OSS_TILES", "1")
	t.Setenv("COLLABORATIVE_ROUTE_TILES", "1")
	s := newTestSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	page := s.get(t, "/c/"+camp.ShareToken, 200)
	if !strings.Contains(page, `data-route-index="/static/map-route-v1.json?v=`) {
		t.Fatal("map did not receive the survey index")
	}
	mux := routeTestMux(t)
	for _, file := range []string{"3/132/98.webp", "1/0/0.bin", "3/0/0.bin", "1/0/0.txt", "1/0/0.bin.webp"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/collaborative-tiles/route-v1/"+file, nil))
		if file == "3/132/98.webp" || file == "1/0/0.bin" {
			u, err := w.Result().Location()
			prefix := "/tiles/route-v1/"
			if strings.HasSuffix(file, ".webp") {
				prefix += "surface-2025-geo-50m/"
			}
			if err != nil || u.Host != "maps.noel-psc.cn" || u.Path != prefix+file {
				t.Fatalf("missing map object %s", file)
			}
		} else if w.Code != 404 {
			t.Errorf("out-of-coverage object %s returned %d", file, w.Code)
		}
	}
}

func TestCollaborativeRouteTileConcurrency(t *testing.T) {
	if testing.Short() {
		t.Skip("manual map load test")
	}
	mux := routeTestMux(t)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 81 {
		wg.Go(func() {
			<-start
			for _, file := range []string{"1/22/16.bin", "1/22/16.webp", "2/66/49.bin", "2/66/49.webp", "3/132/98.bin", "3/132/98.webp"} {
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, httptest.NewRequest("GET", "/collaborative-tiles/route-v1/"+file, nil))
				if w.Code != http.StatusFound {
					t.Errorf("missing %s (%d)", file, w.Code)
				}
			}
		})
	}
	close(start)
	wg.Wait()
}

func TestCollaborativeTileRedirect(t *testing.T) {
	signer := tilesWithProvider(credentials.NewStaticCredentialsProvider("test", "test", "temporary"))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /collaborative-tiles/{file}", signer.serve)
	for _, file := range []string{"1.bin", "10.webp", "0.bin", "11.webp", "1.png", "other.bin", "1%2F2.bin"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", "/collaborative-tiles/"+file, nil))
		if file != "1.bin" && file != "10.webp" {
			if w.Code != 404 || w.Header().Get("Location") != "" {
				t.Errorf("unexpected redirect for %s", file)
			}
			continue
		}
		u, err := w.Result().Location()
		if err != nil || w.Code != 302 || u.Host != "maps.noel-psc.cn" || u.Scheme != "https" || u.Path != "/tiles/stations-v2/"+file || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("invalid tile redirect for %s: status %d", file, w.Code)
		}
		if u.Query().Get("x-oss-signature") == "" || u.Query().Get("x-oss-expires") != "300" {
			t.Fatal("expected temporary OSS V4 signature")
		}
	}
}
