package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"sweet-camp/internal/storage"
)

func testWorkObjects(t *testing.T) *storage.Bucket {
	t.Helper()
	return testBucket(t, "test-media", "private")
}

func testBucket(t *testing.T, name, grant string) *storage.Bucket {
	t.Helper()
	var mu sync.Mutex
	data := map[string][]byte{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "GET" && r.URL.Query().Has("acl") {
			w.Header().Set("Content-Type", "application/xml")
			io.WriteString(w, "<AccessControlPolicy><AccessControlList><Grant>"+grant+"</Grant></AccessControlList></AccessControlPolicy>")
			return
		}
		key := r.URL.Path
		switch r.Method {
		case "PUT":
			b, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			data[key] = b
		case "HEAD":
			b, ok := data[key]
			if !ok {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(b)))
			w.WriteHeader(200)
		case "GET":
			b, ok := data[key]
			if !ok {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			w.Write(b)
		case "DELETE":
			delete(data, key)
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(srv.Close)
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithAdditionalHeaders([]string{"content-length"}).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "temporary")))
	return storage.WithClient(name, srv.URL, client)
}
