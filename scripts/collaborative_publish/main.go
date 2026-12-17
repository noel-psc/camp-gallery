// Command collaborative_publish validates a complete route package locally by default.
// Publishing is opt-in. Existing objects are never overwritten or deleted.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sweet-camp/internal/routetiles"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

const prefix = "tiles/route-v1/"

type fileInfo struct {
	Bytes  int64
	SHA256 string
	Width  int `json:"width,omitempty"`
}

// The 30 m survey shares the same tile IDs and heights. Its checksums alone
// cannot tell us whether it belongs under the new immutable surface prefix.
func (f fileInfo) validSurface(name string) bool {
	if !strings.HasSuffix(name, ".webp") || !strings.Contains(name, "/") {
		return true
	}
	switch name[0] {
	case '1':
		return f.Width == 544
	case '2':
		return f.Width == 348
	case '3':
		return f.Width == 174
	}
	return false
}

func (f fileInfo) matches(data []byte) bool {
	return int64(len(data)) == f.Bytes && fmt.Sprintf("%x", sha256.Sum256(data)) == f.SHA256
}

func inventory(root *os.Root, ids []string) (map[string]fileInfo, int64, error) {
	data, err := root.ReadFile("manifest.json")
	if err != nil {
		return nil, 0, err
	}
	var files map[string]fileInfo
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, 0, err
	}
	if len(ids) == 0 || len(files) != 2*len(ids) {
		return nil, 0, errors.New("manifest does not match the map index")
	}
	var total int64
	for _, id := range ids {
		for _, ext := range []string{".bin", ".webp"} {
			name := id + ext
			f := files[name]
			if !f.validSurface(name) {
				return nil, 0, fmt.Errorf("expected 50 m surface manifest, check image width: %s", name)
			}
			buf, err := root.ReadFile(prefix + name)
			if err != nil || f.Bytes <= 0 || !f.matches(buf) {
				return nil, 0, fmt.Errorf("local checksum failed: %s", name)
			}
			total += f.Bytes
		}
	}
	return files, total, nil
}

func objectKey(name string) string {
	if !strings.Contains(name, "/") {
		return routetiles.Prefix() + "tiles/stations-v2/" + name
	}
	return routetiles.Key(name)
}

func publish(ctx context.Context, client *oss.Client, name string, data []byte, f fileInfo, write bool) error {
	bucket, key := routetiles.Bucket(), objectKey(name)
	if write {
		if !f.matches(data) {
			return errors.New("changed since validation")
		}
		mime, forbid := "application/octet-stream", "true"
		if filepath.Ext(name) == ".webp" {
			mime = "image/webp"
		}
		_, err := client.PutObject(ctx, &oss.PutObjectRequest{
			Bucket: &bucket, Key: &key, Body: bytes.NewReader(data), ContentType: &mime, ForbidOverwrite: &forbid,
		})
		if err != nil {
			var service *oss.ServiceError
			if !errors.As(err, &service) || service.Code != "FileAlreadyExists" {
				return errors.New("upload failed; check publisher authorization and connectivity")
			}
		}
	}
	// A duplicate is only a successful resume after verifying the remote bytes.
	result, err := client.GetObject(ctx, &oss.GetObjectRequest{Bucket: &bucket, Key: &key})
	if err != nil {
		return errors.New("remote read failed")
	}
	defer result.Body.Close()
	actual, err := io.ReadAll(io.LimitReader(result.Body, f.Bytes+1))
	if err != nil || !f.matches(actual) {
		return errors.New("remote checksum mismatch; do not activate this release")
	}
	return nil
}

// Station details are shipped with the site, not part of the terrain manifest.
func stationInventory(dir string) (map[string]fileInfo, int64, error) {
	files := make(map[string]fileInfo, 20)
	var total int64
	for n := 1; n <= 10; n++ {
		for _, ext := range []string{"bin", "webp"} {
			name := fmt.Sprintf("%d.%s", n, ext)
			b, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || len(b) == 0 {
				return nil, 0, fmt.Errorf("missing station detail: %s", name)
			}
			total += int64(len(b))
			files[name] = fileInfo{Bytes: int64(len(b)), SHA256: fmt.Sprintf("%x", sha256.Sum256(b))}
		}
	}
	return files, total, nil
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	folder := flag.String("dir", filepath.Join(home, ".cache/camp-gallery/route-geo-50m"), "local release directory")
	mode := flag.String("mode", "local", "local, upload, verify, plan (read only), or copy (OSS to OSS)")
	manifest := flag.String("manifest", "", "write verified inventory in local mode; required input for plan and copy")
	source := flag.String("source-bucket", "", "source for same-region OSS copy")
	level := flag.Int("level", 0, "one level (1..3) or all (0)")
	stations := flag.Bool("stations", false, "also publish bundled station details")
	flag.Parse()
	remote := *mode == "plan" || *mode == "copy"
	if (!remote && *mode != "local" && *mode != "upload" && *mode != "verify") || *level < 0 || *level > 3 || flag.NArg() != 0 {
		return errors.New("invalid mode, level or arguments")
	}
	index, err := os.ReadFile("web/static/map-route-v1.json")
	if err != nil {
		return err
	}
	var ids []string
	if err := json.Unmarshal(index, &ids); err != nil {
		return err
	}
	if remote {
		if *level != 0 || *stations {
			return errors.New("plan and copy use a complete inventory including station details")
		}
		return migrateMap(*mode, *source, *manifest, ids)
	}
	root, err := os.OpenRoot(*folder)
	if err != nil {
		return err
	}
	defer root.Close()
	files, total, err := inventory(root, ids)
	if err != nil {
		return err
	}
	const details = "web/static/vendor/detail"
	if *stations {
		if *level != 0 {
			return errors.New("-stations requires the complete route")
		}
		stationFiles, size, err := stationInventory(details)
		if err != nil {
			return err
		}
		for name, f := range stationFiles {
			files[name] = f
		}
		total += size
	}
	fmt.Printf("local: %d verified files, %d bytes\n", len(files), total)
	if *mode == "local" {
		if *manifest != "" {
			if !*stations {
				return errors.New("-manifest requires -stations")
			}
			out, err := os.OpenFile(*manifest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			return errors.Join(json.NewEncoder(out).Encode(files), out.Close())
		}
		return nil
	}
	if (os.Getenv("MAP_OSS_BUCKET") == "") != (os.Getenv("MAP_OSS_DOMAIN") == "") {
		return errors.New("specify both MAP_OSS_BUCKET and MAP_OSS_DOMAIN for a new destination")
	}
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint(routetiles.Origin()).
		WithUseCName(true).WithCredentialsProvider(credentials.NewEnvironmentVariableCredentialsProvider()))
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	jobs := make(chan string)
	var wg sync.WaitGroup
	var first error
	var once sync.Once
	for range 4 {
		wg.Go(func() {
			for name := range jobs {
				if ctx.Err() != nil {
					return
				}
				var data []byte
				var err error
				if *mode == "upload" {
					if strings.Contains(name, "/") {
						data, err = root.ReadFile(prefix + name)
					} else {
						data, err = os.ReadFile(filepath.Join(details, name))
					}
				}
				if err == nil {
					tileCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
					err = publish(tileCtx, client, name, data, files[name], *mode == "upload")
					cancel()
				}
				if err != nil {
					once.Do(func() { first = fmt.Errorf("%s: %w", name, err); stop() })
					return
				}
			}
		})
	}
	count := 0
send:
	for name := range files {
		if *level != 0 && int(name[0]-'0') != *level {
			continue
		}
		select {
		case jobs <- name:
			count++
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if first == nil {
		fmt.Printf("remote: %d verified files\n", count)
	}
	return first
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
