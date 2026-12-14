package main

import (
	"fmt"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestConditionalMapCopy(t *testing.T) {
	for _, tc := range []struct {
		label, src, dst, after, want string
		write                        bool
		puts                         int
	}{
		{"plan", "tile", "", "", "ready", false, 0}, {"copy", "tile", "", "tile", "verified", true, 1}, {"resume", "", "tile", "", "verified", true, 0}, {"missing", "", "", "", "missing", true, 0}, {"changed source", "bad", "", "", "", true, 0}, {"conflict", "tile", "bad", "", "", true, 0}, {"readback", "tile", "", "bad", "", true, 1}, {"denied", "denied", "", "", "", true, 0},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dst := tc.dst
			puts := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "PUT" {
					puts++
					if r.Header.Get("x-oss-tagging-directive") != "REPLACE" || r.Header.Get("x-oss-tagging") != "" {
						t.Error("map release must not propagate tags")
					}
					if r.URL.Path != "/new-bucket/tiles/test" || strings.TrimPrefix(r.Header.Get("x-oss-copy-source"), "/") != "old-bucket/tiles/test" || r.Header.Get("x-oss-forbid-overwrite") != "true" || r.Header.Get("x-oss-copy-source-if-match") != "\"version\"" {
						t.Error("unsafe copy")
					}
					dst = tc.after
					fmt.Fprint(w, "<CopyObjectResult><ETag>new</ETag></CopyObjectResult>")
					return
				}
				b := dst
				if r.URL.Path == "/old-bucket/tiles/test" {
					b = tc.src
				}
				if b == "denied" {
					w.WriteHeader(403)
					fmt.Fprint(w, "<Error><Code>AccessDenied</Code></Error>")
					return
				}
				if b == "" {
					w.WriteHeader(404)
					fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
					return
				}
				w.Header().Set("ETag", "\"version\"")
				fmt.Fprint(w, b)
			}))
			defer srv.Close()
			client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUsePathStyle(true).WithEndpoint(srv.URL).WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test")))
			c := copier{client, "old-bucket", "new-bucket"}
			status, err := c.transfer(t.Context(), "tiles/test", info([]byte("tile")), tc.write)
			if (err != nil) != (tc.want == "") || err == nil && status != tc.want || puts != tc.puts {
				t.Fatalf("%s: %v puts %d", status, err, puts)
			}
		})
	}
}
