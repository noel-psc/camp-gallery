package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
	"sweet-camp/internal/media"
)

func TestCollaborativeScenario07ExportAndLegacyZeroRegression(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)

	// Legacy SWEET camp still works completely untouched
	s.upload(t, "token-0", identity.Token(), "旧营照片", "legacy.png", tinyPNG, 200)
	if !strings.Contains(s.get(t, "/s/token-0", 200), "旧营照片") {
		t.Fatal("legacy student space broken")
	}

	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 1)
	_, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "导出测试图",
	}, "files", "exp.png", tinyPNG)
	assetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))

	individualPrefix := testWorkPrefix(t, s.app, "individual", 1)
	collaborativePrefix := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	for _, prefix := range []workPrefix{individualPrefix, collaborativePrefix} {
		files, err := filepath.Glob(filepath.Join(s.app.cfg.DataDir, "uploads", string(prefix), "originals", "*.png"))
		if err != nil || len(files) != 1 || individualPrefix == collaborativePrefix {
			t.Fatalf("storage isolation broken: %s files=%v err=%v", prefix, files, err)
		}
	}

	st1, _ := collaborative.GetStationByNo(context.Background(), s.app.db, camp.ID, 1)
	sh, _ := collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, st1.ID)
	s.post(t, fmt.Sprintf("/admin/collaborative/publish?campaign=%d&station=%d", camp.ID, st1.ID), url.Values{
		"showcase_id":   {fmt.Sprintf("%d", sh.ID)},
		"draft_version": {fmt.Sprintf("%d", sh.DraftVersion)},
		"draft_title":   {"导出已发布成果"},
		"item_asset_id": {fmt.Sprintf("%d", assetID)},
		"action":        {"publish"},
	}, 303)

	expResp, err := s.client.Get(fmt.Sprintf("%s/admin/collaborative/export?campaign=%d", s.server.URL, camp.ID))
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, _ := io.ReadAll(expResp.Body)
	expResp.Body.Close()
	if expResp.StatusCode != 200 {
		t.Fatalf("export = %d", expResp.StatusCode)
	}
	zr, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatal(err)
	}
	var hasRoster, hasManifest, hasRaw, hasPub bool
	for _, f := range zr.File {
		switch {
		case f.Name == "学生名单.csv":
			hasRoster = true
		case f.Name == "素材与成果关联清单.csv":
			hasManifest = true
		case strings.HasPrefix(f.Name, "原始素材/"):
			hasRaw = true
		case strings.HasPrefix(f.Name, "已发布成果/"):
			hasPub = true
		}
	}
	if !hasRoster || !hasManifest || !hasRaw || !hasPub {
		t.Fatalf("export missing sections: roster=%v manifest=%v raw=%v pub=%v", hasRoster, hasManifest, hasRaw, hasPub)
	}
}

func TestCollaborativeVendor3DAssetsServed(t *testing.T) {
	s := newTestSite(t)
	if s.app.assetHashes["vendor/map-region.geo.json"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-region.geo.json")
	}
	if s.app.assetHashes["vendor/map-dem.bin"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-dem.bin")
	}
	if s.app.assetHashes["vendor/map-satellite.webp"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-satellite.webp")
	}
	if s.app.assetHashes["vendor/map-normal.webp"] == "" {
		t.Fatal("missing precomputed hash for nested vendor/map-normal.webp")
	}

	checks := []struct {
		path   string
		substr string
	}{
		{"/static/collaborative-map-three.mjs", "javascript"},
		{"/static/collaborative-terrain.mjs", "javascript"},
		{"/static/vendor/map-terrain.bin", "octet-stream"},
		{"/static/vendor/map-region.geo.json", "json"},
		{"/static/vendor/map-dem.bin", "octet-stream"},
		{"/static/vendor/map-satellite.webp", "webp"},
		{"/static/vendor/map-normal.webp", "webp"},
		{"/static/vendor/three.module.min.mjs", "javascript"},
		{"/static/vendor/OrbitControls.mjs", "javascript"},
	}
	for _, tc := range checks {
		resp, err := s.client.Get(s.server.URL + tc.path)
		if err != nil {
			t.Fatalf("GET %s failed: %v", tc.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || len(body) == 0 {
			t.Fatalf("GET %s = %d len=%d", tc.path, resp.StatusCode, len(body))
		}
		ct := strings.ToLower(resp.Header.Get("Content-Type"))
		if !strings.Contains(ct, tc.substr) {
			t.Fatalf("GET %s Content-Type = %q, want substring %q", tc.path, ct, tc.substr)
		}
	}

	for _, removed := range []string{
		"/static/vendor/echarts.min.js",
		"/static/vendor/echarts-gl.min.js",
		"/static/vendor/map-satellite.jpg",
		"/static/collaborative-map-compare.mjs",
		"/static/collaborative-map-echarts.mjs",
	} {
		resp, err := s.client.Get(s.server.URL + removed)
		if err != nil {
			t.Fatalf("GET %s failed: %v", removed, err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("GET removed asset %s = %d, want 404", removed, resp.StatusCode)
		}
	}

	camp := collaborativeDefaultCampaign(t, s.app)
	routeHTML := s.get(t, "/c/"+camp.ShareToken, 200)
	for _, want := range []string{
		`collaborative-map-three.mjs?v=`,
		`vendor/map-region.geo.json?v=`,
		`vendor/map-dem.bin?v=`,
		`vendor/map-satellite.webp?v=`,
		`vendor/map-normal.webp?v=`,
		`vendor/map-terrain.bin?v=`,
		`id="collaborative-mode-cloud"`,
		`id="collaborative-mode-model"`,
		`id="collaborative-texture-retry"`,
		`id="collaborative-toggle-contours"`,
	} {
		if !strings.Contains(routeHTML, want) {
			t.Fatalf("route page missing %q", want)
		}
	}
	if strings.Contains(routeHTML, "data-map-engine") {
		t.Fatal("route page should not expose temporary engine comparison switcher")
	}
}

func TestCollaborativeJPEGExifAfterXMP(t *testing.T) {
	exifJPEG := buildExifRotatedJPEG(t, 32, 24, 6)
	xmpPayload := []byte("http://ns.adobe.com/xap/1.0/\x00<x:xmpmeta/>")
	xmpSegLen := 2 + len(xmpPayload)
	var withXMPFirst bytes.Buffer
	withXMPFirst.Write(exifJPEG[:2]) // SOI
	withXMPFirst.Write([]byte{0xFF, 0xE1, byte(xmpSegLen >> 8), byte(xmpSegLen)})
	withXMPFirst.Write(xmpPayload)
	withXMPFirst.Write(exifJPEG[2:])

	if got := media.JPEGOrientation(bytes.NewReader(withXMPFirst.Bytes())); got != 6 {
		t.Fatalf("readJPEGExifOrientation with XMP before Exif = %d, want 6", got)
	}
}
