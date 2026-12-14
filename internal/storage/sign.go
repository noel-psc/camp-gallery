package storage

import (
	"context"
	"mime"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
)

func (o *Bucket) sign(ctx context.Context, request any, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > time.Hour {
		return "", errObject
	}
	link, err := o.public.Presign(ctx, request, func(p *oss.PresignOptions) { p.Expires = ttl })
	if err != nil {
		return "", errObject
	}
	return link.URL, nil
}

func (o *Bucket) SignedGet(ctx context.Context, key, filename string, download bool, ttl time.Duration) (string, error) {
	mode := "inline"
	if download {
		mode = "attachment"
	}
	disposition := mime.FormatMediaType(mode, map[string]string{"filename": filename})
	return o.sign(ctx, &oss.GetObjectRequest{Bucket: &o.bucket, Key: &key, ResponseContentDisposition: &disposition, ResponseCacheControl: oss.Ptr("private, no-store")}, ttl)
}

func (o *Bucket) SignedHead(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return o.sign(ctx, &oss.HeadObjectRequest{Bucket: &o.bucket, Key: &key}, ttl)
}

func (o *Bucket) SignedPart(ctx context.Context, key string, size int64, sha256hex string) (string, error) {
	if !strings.HasPrefix(key, "staging/") || size <= 0 || size > 2<<20 || len(sha256hex) != 64 {
		return "", errObject
	}
	return o.sign(ctx, &oss.PutObjectRequest{Bucket: &o.bucket, Key: &key, ContentLength: &size, ContentType: oss.Ptr("application/octet-stream")}, 5*time.Minute)
}
