package app

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"sweet-camp/internal/identity"
)

func TestByteBudgetIsSharedAndCancellable(t *testing.T) {
	budget := newByteBudget(128 << 10)
	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reader := pacedReader{ctx: context.Background(), reader: bytes.NewReader(make([]byte, 32<<10)), budget: budget}
			if _, err := io.Copy(io.Discard, reader); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 650*time.Millisecond {
		t.Fatalf("global rate was exceeded: %v", elapsed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := budget.wait(ctx, 1); err != context.Canceled {
		t.Fatalf("cancellation not propagated: %v", err)
	}
	// Cancelling a queued waiter must not postpone later transfers.
	budget.next = time.Now().Add(time.Second)
	ctx, cancel = context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	before := budget.next
	if err := budget.wait(ctx, bandwidthChunk); err != context.DeadlineExceeded {
		t.Fatalf("waiting did not time out: %v", err)
	}
	if !budget.next.Equal(before) {
		t.Fatal("cancelled transfer reserved future bandwidth")
	}
}

func TestFullUploadSlotsAndQueueKeepControlPagesResponsive(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 12)
	s.login(t)
	s.app.uploadBudget = newByteBudget(256 << 10)
	payload := append(append([]byte{}, tinyPNG...), make([]byte, 64<<10)...)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.upload(t, "token-"+strconv.Itoa(i), identity.Token(), "拥挤时上传", "作品.png", payload, 200)
		}(i)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(s.app.uploadQueue) <= cap(s.app.uploadSlots) {
		if time.Now().After(deadline) {
			t.Fatal("test did not fill the upload queue")
		}
		time.Sleep(time.Millisecond)
	}
	start := time.Now()
	for _, path := range []string{"/", "/admin", "/healthz"} {
		s.get(t, path, 200)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("control requests stalled behind uploads: %v", elapsed)
	}
	wg.Wait()
	if count := s.workCount(t); count != 12 {
		t.Fatalf("queued requests did not all complete: %d", count)
	}
	s.assertClean(t)
}

func TestMediaAndExportUseOneDownloadBudget(t *testing.T) {
	s := newTestSite(t)
	s.seed(t, 1)
	s.login(t)
	payload := append(append([]byte{}, tinyPNG...), make([]byte, 128<<10)...)
	s.upload(t, "token-0", identity.Token(), "测试", "图片.png", payload, 200)
	s.app.downloadBudget = newByteBudget(128 << 10)
	start := time.Now()
	var wg sync.WaitGroup
	for _, path := range []string{"/s/token-0/file/1", "/admin/export?activity=1"} {
		wg.Add(1)
		go func(path string) {
			defer wg.Done()
			response, err := s.client.Get(s.server.URL + path)
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			_, err = io.Copy(io.Discard, response.Body)
			if err != nil || response.StatusCode != http.StatusOK {
				t.Errorf("download failed: %d %v", response.StatusCode, err)
			}
		}(path)
	}
	s.get(t, "/healthz", 200)
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 1500*time.Millisecond {
		t.Fatalf("media and ZIP did not share the same cap: %v", elapsed)
	}
}

func TestLongTransfersSurviveServerTimeouts(t *testing.T) {
	cfg := testConfig(t.TempDir())
	app, err := NewApp(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.Close() })

	server := httptest.NewUnstartedServer(app)
	server.Config.ReadHeaderTimeout = 10 * time.Second
	server.Config.ReadTimeout = 150 * time.Millisecond
	server.Config.WriteTimeout = 150 * time.Millisecond
	server.Config.IdleTimeout = 60 * time.Second
	server.Start()
	t.Cleanup(server.Close)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Jar:           jar,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	s := &testSite{app: app, server: server, client: client}
	body := s.get(t, "/admin/login", 200)
	match := csrfPattern.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatal("CSRF token not rendered")
	}
	s.csrf = match[1]
	s.seed(t, 1)
	s.login(t)

	payload := append(append([]byte{}, tinyPNG...), make([]byte, 128<<10)...)
	app.uploadBudget = newByteBudget(192 << 10)
	app.downloadBudget = newByteBudget(192 << 10)

	start := time.Now()
	s.upload(t, "token-0", identity.Token(), "超时测试", "大图.png", payload, 200)
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("upload completed too fast to exercise server timeouts: %v", elapsed)
	}

	start = time.Now()
	response, err := s.client.Get(server.URL + "/s/token-0/file/1?download=1")
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("media download failed: %d", response.StatusCode)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("media download size = %d, want %d", len(got), len(payload))
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("media download completed too fast to exercise WriteTimeout: %v", elapsed)
	}

	start = time.Now()
	response, err = s.client.Get(server.URL + "/admin/export?activity=1")
	if err != nil {
		t.Fatal(err)
	}
	zipBytes, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("export failed: %d", response.StatusCode)
	}
	if elapsed := time.Since(start); elapsed < 250*time.Millisecond {
		t.Fatalf("export completed too fast to exercise WriteTimeout: %v", elapsed)
	}
	reader, err := zip.NewReader(bytes.NewReader(zipBytes), int64(len(zipBytes)))
	if err != nil {
		t.Fatalf("invalid zip archive: %v", err)
	}
	var hasManifest, hasImage bool
	for _, entry := range reader.File {
		if entry.Name == "作品清单.csv" {
			hasManifest = true
		}
		if strings.HasSuffix(entry.Name, "_大图.png") {
			hasImage = true
			rc, err := entry.Open()
			if err != nil {
				t.Fatal(err)
			}
			content, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(content, payload) {
				t.Fatalf("zip entry %q size = %d, want %d", entry.Name, len(content), len(payload))
			}
		}
	}
	if !hasManifest || !hasImage {
		t.Fatalf("unexpected zip contents: manifest=%v image=%v", hasManifest, hasImage)
	}
}
