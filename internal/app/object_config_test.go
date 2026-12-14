package app

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func clearObjectEnv(t *testing.T) {
	t.Helper()
	for _, prefix := range []string{"WORK", "ASSET", "MAP"} {
		for _, field := range []string{"BUCKET", "ROLE", "DOMAIN"} {
			t.Setenv(prefix+"_OSS_"+field, "")
		}
	}
}

func TestWorkObjectModes(t *testing.T) {
	clearObjectEnv(t)
	for _, tc := range []struct {
		name, work, role, asset, assetRole string
		invalid                            bool
	}{
		{"local", "", "", "", "", false},
		{"works", "camp-work", "teacher", "", "", false},
		{"materials", "", "", "camp-asset", "teacher", false},
		{"materials shared role", "", "teacher", "camp-asset", "", false},
		{"separate roles", "camp-work", "student", "camp-asset", "teacher", false},
		{"no work role", "camp-work", "", "camp-asset", "teacher", true},
		{"no material role", "", "", "camp-asset", "", true},
		{"orphan work role", "", "student", "", "", true},
		{"orphan material role", "camp-work", "student", "", "teacher", true},
		{"bad material bucket", "camp-work", "student", "bad/path", "teacher", true},
		{"bad work bucket", "-work", "student", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WORK_OSS_BUCKET", tc.work)
			t.Setenv("WORK_OSS_ROLE", tc.role)
			t.Setenv("ASSET_OSS_BUCKET", tc.asset)
			t.Setenv("ASSET_OSS_ROLE", tc.assetRole)
			works, materials, err := configuredObjects()
			if (err != nil) != tc.invalid {
				t.Fatalf("unexpected configuration result: %v", err)
			}
			if !tc.invalid && ((works != nil) != (tc.work != "") || (materials != nil) != (tc.asset != "")) {
				t.Fatal("enabled the wrong storage backend")
			}
		})
	}
	for _, prefix := range []string{"WORK", "ASSET"} {
		t.Run(prefix+" domain", func(t *testing.T) {
			t.Setenv(prefix+"_OSS_DOMAIN", "assets.example.org")
			if _, _, err := configuredObjects(); err == nil {
				t.Fatal("domain without bucket was ignored")
			}
			t.Setenv(prefix+"_OSS_BUCKET", "camp-files")
			t.Setenv(prefix+"_OSS_ROLE", "teacher")
			t.Setenv(prefix+"_OSS_DOMAIN", "https://assets.example.org/files")
			if _, _, err := configuredObjects(); err == nil {
				t.Fatal("invalid domain was ignored")
			}
		})
	}
}

func TestWorkObjectMapIsolation(t *testing.T) {
	clearObjectEnv(t)
	t.Setenv("ASSET_OSS_BUCKET", "course-files")
	t.Setenv("ASSET_OSS_DOMAIN", "course.example.org")
	t.Setenv("ASSET_OSS_ROLE", "teaching")
	t.Setenv("MAP_OSS_BUCKET", "course-files")
	t.Setenv("MAP_OSS_DOMAIN", "course.example.org")
	t.Setenv("WORK_OSS_BUCKET", "student-work")
	t.Setenv("WORK_OSS_ROLE", "students")
	if _, _, err := configuredObjects(); err != nil || tileRole() != "teaching" {
		t.Fatalf("tiles cannot use the shared course bucket: %v", err)
	}
	t.Setenv("MAP_OSS_ROLE", "tiles")
	if tileRole() != "tiles" {
		t.Fatal("explicit tile role overridden")
	}
	t.Setenv("MAP_OSS_DOMAIN", "tiles.example.org")
	t.Setenv("WORK_OSS_DOMAIN", "tiles.example.org")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared tile and work origins accepted")
	}
	t.Setenv("WORK_OSS_DOMAIN", "")
	t.Setenv("MAP_OSS_BUCKET", "student-work")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared tile and work buckets accepted")
	}
}

func TestWorkObjectPolicy(t *testing.T) {
	clearObjectEnv(t)
	t.Setenv("WORK_OSS_BUCKET", "noel-camp-maps")
	t.Setenv("WORK_OSS_ROLE", "role")
	t.Setenv("ASSET_OSS_BUCKET", "test-assets")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("map bucket accepted")
	}
	t.Setenv("WORK_OSS_BUCKET", "test-works")
	t.Setenv("ASSET_OSS_BUCKET", "test-works")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared bucket accepted")
	}
	t.Setenv("ASSET_OSS_BUCKET", "test-assets")
	o, _, err := configuredObjects()
	if err != nil {
		t.Fatal(err)
	}
	if o.Origin() != "https://test-works.oss-cn-shanghai.aliyuncs.com" {
		t.Fatal(o.Origin())
	}
	t.Setenv("WORK_OSS_DOMAIN", "media.example.org")
	t.Setenv("ASSET_OSS_DOMAIN", "media.example.org")
	if _, _, err := configuredObjects(); err == nil {
		t.Fatal("shared domain accepted")
	}
	t.Setenv("ASSET_OSS_DOMAIN", "assets.example.org")
	custom, assets, err := configuredObjects()
	if err != nil || assets.Origin() != "https://assets.example.org" || custom.Origin() != "https://media.example.org" {
		t.Fatal("custom domain unavailable")
	}
	t.Setenv("WORK_OSS_BUCKET", "")
	t.Setenv("WORK_OSS_ROLE", "")
	t.Setenv("ASSET_OSS_DOMAIN", "")
	t.Setenv("ASSET_OSS_BUCKET", "")
	t.Setenv("WORK_OSS_DOMAIN", "")
	s := newTestSite(t)
	s.seed(t, 1)
	s.app.objects = o
	r := httptest.NewRecorder()
	s.app.ServeHTTP(r, httptest.NewRequest("GET", "/s/token-0", nil))
	if !strings.Contains(r.Body.String(), `data-oss-upload="1"`) || strings.Count(r.Header().Get("Content-Security-Policy"), o.Origin()) != 3 {
		t.Fatal("direct upload or media origin missing")
	}
}
