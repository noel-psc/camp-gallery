package app

import (
	"context"
	"fmt"
	"image"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func awaitCollaborativeImage(t *testing.T, s *testSite, campaignID, assetID int64) collaborative.Asset {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		asset, err := collaborative.GetAsset(t.Context(), s.app.db, campaignID, assetID)
		if err != nil {
			t.Fatal(err)
		}
		if asset.PreviewFilename != "" {
			return asset
		}
		if time.Now().After(deadline) {
			t.Fatalf("background JPEG preview not ready for asset %d", assetID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestCollaborativeScenario06LimitsThumbnailsAnd81Concurrency(t *testing.T) {
	s := newStudentSubmissionSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 81)
	// EXIF rotated JPEG thumbnail check (40x20 with Orientation=6 -> 20x40)
	exifJPG := buildExifRotatedJPEG(t, 40, 20, 6)
	code, res, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(), "title": "竖图纠偏",
	}, "files", "portrait.jpg", exifJPG)
	if code != 200 {
		t.Fatalf("exif jpg upload failed: %d", code)
	}
	exifAssetID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	exifAsset := awaitCollaborativeImage(t, s, camp.ID, exifAssetID)
	prefix := testWorkPrefix(t, s.app, "collaborative", camp.ID)
	thumbFile, err := s.app.files.Open(prefix.key(workFile{exifAsset.PreviewFilename, true}))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := image.DecodeConfig(thumbFile)
	thumbFile.Close()
	if err != nil || cfg.Width != 20 || cfg.Height != 40 {
		t.Fatalf("EXIF orientation not applied to thumb: %dx%d err=%v", cfg.Width, cfg.Height, err)
	}

	// WebP upload succeeds cleanly (skips thumbnail, serves image/webp) and .mov serves video/quicktime
	code, res, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(),
	}, "files", "pic.webp", buildMinimalWebP())
	if code != 200 {
		t.Fatalf("webp upload failed: %d", code)
	}
	webpID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	wResp, _ := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d", s.server.URL, students[0].Token, webpID))
	wResp.Body.Close()
	if wResp.Header.Get("Content-Type") != "image/webp" {
		t.Fatalf("webp content type = %q", wResp.Header.Get("Content-Type"))
	}

	code, res, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(),
	}, "files", "clip.mov", buildMinimalMP4())
	if code != 200 {
		t.Fatalf("mov upload failed: %d", code)
	}
	movID := int64(res["assets"].([]any)[0].(map[string]any)["ID"].(float64))
	mResp, _ := s.client.Get(fmt.Sprintf("%s/m/%s/media/%d", s.server.URL, students[0].Token, movID))
	mResp.Body.Close()
	if mResp.Header.Get("Content-Type") != "video/quicktime" {
		t.Fatalf("mov content type = %q", mResp.Header.Get("Content-Type"))
	}

	// Oversized image limit check (set max_image_mb=1, send 1.5MB PNG -> 413)
	_, _ = s.app.db.Exec("UPDATE collaborative_sessions SET max_image_mb=1 WHERE id=?", camp.ID)
	bigPNG := append(append([]byte{}, tinyPNG...), make([]byte, (3<<20)/2)...)
	code, _, _ = collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+students[0].Token+"/upload", map[string]string{
		"csrf": s.csrf, "request_id": identity.Token(),
	}, "files", "big.png", bigPNG)
	if code != 413 {
		t.Fatalf("oversized image expected 413, got %d", code)
	}
	_, _ = s.app.db.Exec("UPDATE collaborative_sessions SET max_image_mb=10 WHERE id=?", camp.ID)

	if testing.Short() {
		return
	}
	// Manual load check: 9 teacher groups and 81 students.
	groups, err := collaborative.ListGroups(context.Background(), s.app.db, camp.ID)
	if err != nil {
		t.Fatal(err)
	}
	studentImg := append(append([]byte{}, tinyPNG...), make([]byte, 2<<20)...)

	var wg sync.WaitGroup
	var errCount atomic.Int64
	for g := range groups {
		wg.Add(1)
		go func(grp collaborative.Group) {
			defer wg.Done()
			c, _, _ := collaborativeUploadMultipart(t, s.client, fmt.Sprintf("%s/admin/collaborative/upload?campaign=%d&mode=group", s.server.URL, camp.ID), map[string]string{
				"csrf": s.csrf, "request_id": identity.Token(), "group_id": fmt.Sprintf("%d", grp.ID), "title": grp.Name + "并发",
			}, "files", "grp.png", tinyPNG)
			if c != 200 {
				errCount.Add(1)
			}
		}(groups[g])
	}
	for i := range students {
		wg.Add(1)
		go func(st collaborative.Student) {
			defer wg.Done()
			c, _, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+"/m/"+st.Token+"/upload", map[string]string{
				"csrf": s.csrf, "request_id": identity.Token(), "title": st.Name,
			}, "files", "stu.png", studentImg)
			if c != 200 {
				errCount.Add(1)
			}
		}(students[i])
	}
	// Concurrent public/admin/healthz/legacy access during upload storm
	for _, p := range []string{"/", "/healthz", "/c/" + camp.ShareToken, "/admin/collaborative/students"} {
		s.get(t, p, 200)
	}
	wg.Wait()
	if errCount.Load() != 0 {
		t.Fatalf("concurrent upload failures = %d", errCount.Load())
	}

	allAssets, err := collaborative.ListAssets(context.Background(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil {
		t.Fatal(err)
	}
	// 3 earlier (exif+webp+mov) + 9 group + 81 student = 93 assets
	if len(allAssets) != 93 {
		t.Fatalf("expected 93 assets, got %d", len(allAssets))
	}
}
