// Command hl_publish validates a complete route package locally by default.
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
			buf, err := root.ReadFile(prefix + name)
			if err != nil || f.Bytes <= 0 || !f.matches(buf) {
				return nil, 0, fmt.Errorf("local checksum failed: %s", name)
			}
			total += f.Bytes
		}
	}
	return files, total, nil
}

func publish(ctx context.Context, client *oss.Client, name string, data []byte, f fileInfo, write bool) error {
	bucket, key := "noel-camp-maps", routetiles.Key(name)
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

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	folder := flag.String("dir", filepath.Join(home, ".cache/camp-gallery/route-surface-2025"), "local release directory")
	mode := flag.String("mode", "local", "local, upload (create only and read back), or verify (read only)")
	level := flag.Int("level", 0, "one level (1..3) or all (0)")
	flag.Parse()
	if (*mode != "local" && *mode != "upload" && *mode != "verify") || *level < 0 || *level > 3 || flag.NArg() != 0 {
		return errors.New("invalid mode, level or arguments")
	}
	root, err := os.OpenRoot(*folder)
	if err != nil {
		return err
	}
	defer root.Close()
	index, err := os.ReadFile("static/hl-route-v1.json")
	if err != nil {
		return err
	}
	var ids []string
	if err := json.Unmarshal(index, &ids); err != nil {
		return err
	}
	files, total, err := inventory(root, ids)
	if err != nil {
		return err
	}
	fmt.Printf("local: %d verified files, %d bytes\n", len(files), total)
	if *mode == "local" {
		return nil
	}
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint("https://maps.noel-psc.cn").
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
					data, err = root.ReadFile(prefix + name)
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
	for _, id := range ids {
		if *level != 0 && int(id[0]-'0') != *level {
			continue
		}
		for _, ext := range []string{".bin", ".webp"} {
			select {
			case jobs <- id + ext:
				count++
			case <-ctx.Done():
				break send
			}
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
