package app

import (
	"bytes"
	"compress/gzip"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Only embedded files get a cache entry. Query strings and arbitrary request
// paths must never grow the cache. Leave compressed imagery and media alone.
func staticHandler(files fs.FS, assets map[string]string) http.Handler {
	plain := http.FileServerFS(files)
	encoded := make(map[string]func() []byte)
	for name := range assets {
		switch path.Ext(name) {
		case ".css", ".js", ".mjs", ".json", ".bin":
		default:
			continue
		}
		encoded[name] = sync.OnceValue(func() []byte {
			f, err := files.Open(name)
			if err != nil {
				return nil
			}
			defer f.Close()
			var buf bytes.Buffer
			writer, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
			_, err = io.Copy(writer, f)
			if writer.Close() != nil || err != nil {
				return nil
			}
			return buf.Bytes()
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if compressed := encoded[name]; compressed != nil {
			w.Header().Add("Vary", "Accept-Encoding")
			if r.Header.Get("Range") == "" && acceptsGzip(r.Header) {
				if body := compressed(); body != nil {
					w.Header().Set("Content-Encoding", "gzip")
					w.Header().Set("Content-Length", strconv.Itoa(len(body)))
					http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(body))
					return
				}
			}
		}
		plain.ServeHTTP(w, r)
	})
}

func acceptsGzip(header http.Header) bool {
	for _, line := range header.Values("Accept-Encoding") {
		for item := range strings.SplitSeq(line, ",") {
			coding, weight, weighted := strings.Cut(item, ";")
			if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
				continue
			}
			if !weighted {
				return true
			}
			param, value, _ := strings.Cut(weight, "=")
			q, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
			return strings.EqualFold(strings.TrimSpace(param), "q") && err == nil && q > 0 && q <= 1
		}
	}
	return false
}
