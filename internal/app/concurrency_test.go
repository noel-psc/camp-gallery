package app

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"sweet-camp/internal/identity"
)

func TestTwoSlowUploadsDoNotBlockPages(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 3)
	release := make(chan struct{})
	var wg sync.WaitGroup
	var statuses [2]int
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, typ := multipartBody(s.csrf, identity.Token(), "", "图.png", append(append([]byte{}, tinyPNG...), make([]byte, 128<<10)...))
			reader, writer := io.Pipe()
			request, _ := http.NewRequest("POST", fmt.Sprintf("%s/s/token-%d", s.server.URL, i), reader)
			request.ContentLength = int64(len(body))
			request.Header.Set("Content-Type", typ)
			request.Header.Set("Accept", "application/json")
			go func() { defer writer.Close(); writer.Write(body[:4096]); <-release; writer.Write(body[4096:]) }()
			response, err := s.client.Do(request)
			if err == nil {
				statuses[i] = response.StatusCode
				io.Copy(io.Discard, response.Body)
				response.Body.Close()
			}
		}(i)
	}
	deadline := time.Now().Add(3 * time.Second)
	for s.app.activeUploads.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	active := s.app.activeUploads.Load()
	start := time.Now()
	s.get(t, "/healthz", 200)
	s.get(t, "/", 200)
	elapsed := time.Since(start)
	close(release)
	wg.Wait()
	if active != 2 || elapsed > time.Second || statuses[0] != 200 || statuses[1] != 200 {
		t.Fatalf("pages blocked by uploads: active=%d elapsed=%v statuses=%v", active, elapsed, statuses)
	}
	t.Logf("two slow uploads: homepage and health combined %v", elapsed)
}
func TestEightyOneConcurrentUploads(t *testing.T) {
	if testing.Short() {
		t.Skip("81-client integration check")
	}
	s := newTestSite(t)
	s.seed(t, 81)
	payload := append(append([]byte{}, tinyPNG...), make([]byte, 1<<20)...)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var failures atomic.Int64
	var high atomic.Int64
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				active := s.app.activeUploads.Load()
				for old := high.Load(); active > old; old = high.Load() {
					if high.CompareAndSwap(old, active) {
						break
					}
				}
				time.Sleep(time.Millisecond)
			}
		}
	}()
	started := time.Now()
	for i := 0; i < 81; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body, typ := multipartBody(s.csrf, identity.Token(), "81人测试", "图.png", payload)
			<-start
			request, _ := http.NewRequest("POST", fmt.Sprintf("%s/s/token-%d", s.server.URL, i), bytes.NewReader(body))
			request.Header.Set("Content-Type", typ)
			request.Header.Set("Accept", "application/json")
			response, err := s.client.Do(request)
			if err != nil {
				failures.Add(1)
				return
			}
			io.Copy(io.Discard, response.Body)
			response.Body.Close()
			if response.StatusCode != 200 {
				failures.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(done)
	if failures.Load() != 0 || s.workCount(t) != 81 {
		t.Fatalf("failed=%d works=%d", failures.Load(), s.workCount(t))
	}
	if high.Load() > int64(s.app.cfg.MaxConcurrentUploads) {
		t.Fatalf("concurrency exceeded: %d", high.Load())
	}
	s.assertClean(t)
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	rows, _ := s.app.db.Query("SELECT filename FROM works")
	defer rows.Close()
	for rows.Next() {
		var name string
		rows.Scan(&name)
		info, err := s.app.files.Stat(prefix.key(workFile{name: name}))
		if err != nil || info.Size() != int64(len(payload)) {
			t.Fatal("incomplete file", name, err)
		}
	}
	t.Logf("81 local 1MiB uploads: all successful in %v, active upload high-water=%d (not ECS bandwidth test)", time.Since(started), high.Load())
}
