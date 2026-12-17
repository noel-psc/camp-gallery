package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func info(data []byte) fileInfo {
	return fileInfo{Bytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
}

func TestLocalReleaseRejectsChangedFile(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.MkdirAll(prefix+"1/0", 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]fileInfo{}
	for _, ext := range []string{"bin", "webp"} {
		name := "1/0/0." + ext
		files[name] = info([]byte(ext))
		if err := root.WriteFile(prefix+name, []byte(ext), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{"1/0/0"}
	for _, width := range []int{0, 544} {
		photo := files["1/0/0.webp"]
		photo.Width = width
		files["1/0/0.webp"] = photo
		buf, _ := json.Marshal(files)
		if err := root.WriteFile("manifest.json", buf, 0600); err != nil {
			t.Fatal(err)
		}
		if width == 0 {
			if _, _, err := inventory(root, ids); err == nil {
				t.Fatal("accepted a legacy release under a new surface key")
			}
		}
	}
	if _, size, err := inventory(root, ids); err != nil || size != 7 {
		t.Fatalf("unexpected inventory: %d %v", size, err)
	}
	if err := root.WriteFile(prefix+"1/0/0.bin", []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inventory(root, ids); err == nil {
		t.Fatal("accepted changed payload")
	}
}

func TestStationMigrationIsolatedPrefix(t *testing.T) {
	t.Setenv("MAP_OSS_BUCKET", "camp-assets")
	t.Setenv("MAP_OSS_PREFIX", "courses/history")
	dir := t.TempDir()
	for n := 1; n <= 10; n++ {
		for _, ext := range []string{"bin", "webp"} {
			if err := os.WriteFile(fmt.Sprintf("%s/%d.%s", dir, n, ext), []byte(ext), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	files, _, err := stationInventory(dir)
	if err != nil || len(files) != 20 {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/camp-assets/courses/history/tiles/stations-v2/10.webp" {
			t.Errorf("unexpected operation %s %s", r.Method, r.URL.Path)
		}
		fmt.Fprint(w, "webp")
	}))
	defer server.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint(server.URL).
		WithUseCName(true).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
	if err := publish(t.Context(), client, "10.webp", nil, files["10.webp"], false); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dir + "/2.bin"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := stationInventory(dir); err == nil {
		t.Fatal("incomplete details accepted")
	}
}
func TestRemoteOnlyCreatesAndCompares(t *testing.T) {
	data := []byte("new")
	var stored []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The SDK addresses IP endpoints by path. The production CNAME is
		// covered separately by TestCollaborativeRouteTileCoverage.
		if r.URL.Path != "/noel-camp-maps/tiles/route-v1/surface-2025-geo-50m/2/0/0.webp" {
			t.Errorf("wrong destination: %s", r.URL.Path)
		}
		if r.Method == "PUT" {
			if r.Header.Get("x-oss-forbid-overwrite") != "true" {
				t.Error("unprotected PUT")
			}
			if stored != nil {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(409)
				fmt.Fprint(w, "<Error><Code>FileAlreadyExists</Code></Error>")
				return
			}
			stored, _ = io.ReadAll(r.Body)
			return
		}
		w.Write(stored)
	}))
	defer server.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint(server.URL).
		WithUseCName(true).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
	for _, payload := range [][]byte{data, data, []byte("different")} {
		err := publish(context.Background(), client, "2/0/0.webp", payload, info(payload), true)
		if (err == nil) != (string(payload) == "new") {
			t.Fatalf("unexpected result %v for %s", err, payload)
		}
	}
}
