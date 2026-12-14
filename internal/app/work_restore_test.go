package app

import (
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the same snapshot and decrypt commands operators use, against a
// running test site. The disposable key never enters the user's keyring.
func recoverSnapshot(t *testing.T, source string) string {
	t.Helper()
	site := t.TempDir()
	home, err := os.MkdirTemp("/tmp", "camp-test-gpg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GNUPGHOME", home)
	t.Cleanup(func() {
		exec.Command("gpgconf", "--kill", "gpg-agent").Run()
		os.RemoveAll(home)
	})
	run := func(command string, args ...string) string {
		t.Helper()
		output, err := exec.CommandContext(t.Context(), command, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", command, err, output)
		}
		return string(output)
	}
	const uid = "Test <backup@example.invalid>"
	run("gpg", "--batch", "--pinentry-mode", "loopback", "--passphrase", "", "--quick-gen-key", uid, "rsa2048", "encr", "1d")
	public := filepath.Join(site, "public.gpg")
	run("gpg", "--batch", "--output", public, "--export", uid)
	for _, name := range []string{".env", "docker-compose.yml"} {
		if err := os.WriteFile(filepath.Join(site, name), []byte("# test site\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	tool := filepath.Join("..", "..", "deploy", "backup-db.py")
	archive := filepath.Join(site, "backup.gpg")
	summary := run("python3", tool, "backup", "--site", site, "--data", source, "--recipient", public, "--out", archive)
	_, checksum, ok := strings.Cut(strings.TrimSpace(summary), "sha256=")
	if !ok {
		t.Fatal("missing snapshot checksum")
	}
	dest := filepath.Join(site, "restored")
	run("python3", tool, "restore", archive, "--dest", dest, "--sha256", checksum)
	return filepath.Join(dest, "data")
}

func TestWorkRestoreFromIsolatedSnapshot(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	s.seed(t, 1)
	ctx := t.Context()
	media, assets := testWorkObjects(t), testBucket(t, "test-assets", "private")
	_, materials := materialsPath(t, s, "individual")
	sendMaterial(t, s, materials, s.csrf, "teaching", "讲义.png", tinyPNG, 303)
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	if _, err := s.app.db.Exec(`INSERT INTO works(student_id,filename,original_name,preview_filename,title,created_at)
 VALUES (1,'sample.png','绘画.png','drawing-small.jpg','课堂画作','')`); err != nil {
		t.Fatal(err)
	}
	for _, f := range workFiles("sample.png", "drawing-small.jpg") {
		name := prefix.key(f)
		if err := s.app.files.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := s.app.files.WriteFile(name, tinyPNG, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "copy", media, assets, "all"); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, s.app.cfg.DataDir, "restore", media, assets, "all"); err == nil {
		t.Fatal("restore accepted a live volume")
	}
	dir := recoverSnapshot(t, s.app.cfg.DataDir)
	if err := migrateWorks(ctx, dir, "restore", media, testWorkObjects(t), "all"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing shared file not reported: %v", err)
	}
	for _, mode := range []string{"restore", "restore", "verify"} {
		if err := migrateWorks(ctx, dir, mode, media, assets, "all"); err != nil {
			t.Fatal(err)
		}
	}
	original := filepath.Join(dir, "uploads", string(prefix), "originals", "sample.png")
	if err := os.WriteFile(original, []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "restore", media, assets, "all"); err == nil {
		t.Fatal("accepted conflicting original")
	}
	if b, err := os.ReadFile(original); err != nil || string(b) != "different" {
		t.Fatal("overwrote conflicting original")
	}
	if err := os.Remove(original); err != nil {
		t.Fatal(err)
	}
	if err := migrateWorks(ctx, dir, "restore", media, assets, "all"); err != nil {
		t.Fatal(err)
	}
	app, err := NewApp(testConfig(dir), s.app.logger)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewServer(app)
	defer server.Close()
	recovered := testSite{app: app, server: server, client: server.Client()}
	if !strings.Contains(recovered.get(t, "/s/token-0", 200), "课堂画作") {
		t.Fatal("old QR no longer opens the same work")
	}
	if got := recovered.get(t, "/s/token-0/file/1?v=sample.png", 200); got != string(tinyPNG) {
		t.Fatal("original bytes changed")
	}
}
