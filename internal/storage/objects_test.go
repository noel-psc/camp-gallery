package storage

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

func TestUploadMetadata(t *testing.T) {
	want := map[string]string{"clip.mov": "video/quicktime", "photo.jpg": "image/jpeg", "original.png": "image/png", "movie.mp4": "video/mp4", "report.docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "pack.zip": "application/zip"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		if typ := r.Header.Get("Content-Type"); typ != want[name] {
			t.Errorf("%s uploaded with %q", name, typ)
		}
		io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
	o := Bucket{internal: client, bucket: "test-bucket"}
	for name := range want {
		if err := o.upload(t.Context(), name, strings.NewReader("body"), 4); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStat(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			t.Errorf("unexpected method %s", r.Method)
		}
		switch r.URL.Path {
		case "/test-bucket/exists.png":
			w.Header().Set("Content-Length", "123")
			w.WriteHeader(http.StatusOK)
		case "/test-bucket/missing.png":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
	o := Bucket{internal: client, bucket: "test-bucket"}
	size, err := o.Stat(t.Context(), "exists.png")
	if err != nil || size != 123 {
		t.Fatalf("Stat exists: size=%d err=%v", size, err)
	}
	if _, err := o.Stat(t.Context(), "missing.png"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Stat missing: got %v, want os.ErrNotExist", err)
	}
	if _, err := o.Stat(t.Context(), "boom.png"); err != errObject {
		t.Fatalf("Stat error: got %v, want %v", err, errObject)
	}
}
