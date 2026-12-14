package storage

import (
	"io"
	"net/http"
	"net/http/httptest"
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
