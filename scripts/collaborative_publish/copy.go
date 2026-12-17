package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	"sweet-camp/internal/routetiles"
)

func checkManifest(files map[string]fileInfo, ids []string) error {
	if len(ids) == 0 || len(files) != 2*(len(ids)+10) {
		return errors.New("incomplete tile inventory")
	}
	for i := 1; i <= 10; i++ {
		ids = append(ids, fmt.Sprint(i))
	}
	for _, id := range ids {
		for _, ext := range []string{".bin", ".webp"} {
			f := files[id+ext]
			hash, err := hex.DecodeString(f.SHA256)
			if !f.validSurface(id+ext) || f.Bytes <= 0 || f.Bytes > 1<<30 || err != nil || len(hash) != sha256.Size {
				return fmt.Errorf("invalid tile inventory: %s%s", id, ext)
			}
		}
	}
	return nil
}

type copier struct {
	client       *oss.Client
	source, dest string
}

// Absent objects are distinct from ACL errors and corrupt data. Only the former
// may be created. Return the verified source ETag for a conditional copy.
func (c copier) check(ctx context.Context, bucket, key string, f fileInfo) (string, error) {
	obj, err := c.client.GetObject(ctx, &oss.GetObjectRequest{Bucket: &bucket, Key: &key})
	if err != nil {
		var se *oss.ServiceError
		if errors.As(err, &se) {
			if se.Code == "NoSuchKey" && se.StatusCode == 404 {
				return "", os.ErrNotExist
			}
			return "", fmt.Errorf("%s: GET %d %s", bucket, se.StatusCode, se.Code)
		}
		return "", fmt.Errorf("%s: GET failed", bucket)
	}
	defer obj.Body.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(obj.Body, f.Bytes+1))
	if err != nil || n != f.Bytes || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
		return "", fmt.Errorf("%s: checksum mismatch", bucket)
	}
	if obj.ETag == nil || *obj.ETag == "" {
		return "", fmt.Errorf("%s: missing ETag", bucket)
	}
	return *obj.ETag, nil
}

func (c copier) transfer(ctx context.Context, key string, f fileInfo, write bool) (string, error) {
	_, err := c.check(ctx, c.dest, key, f)
	if err == nil {
		return "verified", nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	etag, err := c.check(ctx, c.source, key, f)
	if errors.Is(err, os.ErrNotExist) {
		return "missing", nil
	}
	if err != nil {
		return "", err
	}
	if !write {
		return "ready", nil
	}
	_, err = c.client.CopyObject(ctx, &oss.CopyObjectRequest{
		SourceBucket: &c.source, SourceKey: &key, Bucket: &c.dest, Key: &key,
		IfMatch: &etag, ForbidOverwrite: oss.Ptr("true"), TaggingDirective: oss.Ptr("REPLACE"),
	})
	if err != nil {
		var se *oss.ServiceError
		if !errors.As(err, &se) {
			return "", errors.New("copy not confirmed")
		}
		if se.Code != "FileAlreadyExists" {
			var denied struct {
				Action string `xml:"AccessDeniedDetail>AuthAction"`
			}
			_ = xml.Unmarshal(se.Snapshot, &denied)
			return "", fmt.Errorf("copy %d %s EC=%s action=%s", se.StatusCode, se.Code, se.EC, denied.Action)
		}
	}
	_, err = c.check(ctx, c.dest, key, f)
	return "verified", err
}

func migrateMap(mode, source, manifest string, ids []string) error {
	dest, role := os.Getenv("MAP_OSS_BUCKET"), os.Getenv("MAP_OSS_ROLE")
	if source == "" || dest == "" || source == dest || role == "" || routetiles.Prefix() != "" {
		return errors.New("set distinct source and destination, MAP_OSS_ROLE and no custom prefix")
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var files map[string]fileInfo
	if err = json.Unmarshal(data, &files); err != nil {
		return err
	}
	if err = checkManifest(files, ids); err != nil {
		return err
	}
	provider := credentials.NewEcsRoleCredentialsProvider(func(o *credentials.EcsRoleCredentialsProviderOptions) { o.RamRole = role })
	client := oss.NewClient(oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithUseInternalEndpoint(true).WithCredentialsProvider(provider))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	acl, err := client.GetBucketAcl(ctx, &oss.GetBucketAclRequest{Bucket: &dest})
	if err != nil || acl.ACL == nil || *acl.ACL != "private" {
		return errors.New("private target bucket required")
	}
	c := copier{client, source, dest}
	jobs := make(chan string)
	var wg sync.WaitGroup
	var mu sync.Mutex
	counts := map[string]int{}
	var first error
	for range 4 {
		wg.Go(func() {
			for name := range jobs {
				if ctx.Err() != nil {
					return
				}
				op, stop := context.WithTimeout(ctx, time.Minute)
				status, err := c.transfer(op, objectKey(name), files[name], mode == "copy")
				stop()
				mu.Lock()
				if err != nil {
					if first == nil {
						first = fmt.Errorf("%s: %w", name, err)
						cancel()
					}
				} else {
					counts[status]++
					if status == "missing" {
						fmt.Println("missing:", name)
					}
				}
				mu.Unlock()
			}
		})
	}
send:
	for name := range files {
		select {
		case jobs <- name:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	fmt.Printf("%s: verified=%d ready=%d missing=%d expected=%d\n", mode, counts["verified"], counts["ready"], counts["missing"], len(files))
	if first != nil {
		return first
	}
	if counts["missing"] > 0 {
		return errors.New("source incomplete; do not activate")
	}
	return nil
}
