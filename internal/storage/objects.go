package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"mime"
	"os"
	"path/filepath"
	"strings"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
)

var mediaTypes = map[string]string{
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".webp": "image/webp",
	".mp4":  "video/mp4",
	".mov":  "video/quicktime",
	".webm": "video/webm",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
}

// MediaType returns an empty string for unsupported media extensions.
func MediaType(ext string) string { return mediaTypes[ext] }

func MediaExtensions(yield func(string) bool) {
	for ext := range mediaTypes {
		if !yield(ext) {
			return
		}
	}
}

// Stat returns the remote object's size without downloading its body.
func (o *Bucket) Stat(ctx context.Context, key string) (int64, error) {
	r, err := o.internal.HeadObject(ctx, &oss.HeadObjectRequest{Bucket: &o.bucket, Key: &key})
	if err != nil {
		var service *oss.ServiceError
		if errors.As(err, &service) && (service.StatusCode == 404 || service.Code == "NoSuchKey") {
			return 0, os.ErrNotExist
		}
		return 0, errObject
	}
	return r.ContentLength, nil
}

// Never return SDK errors: they can contain request credentials or signed URLs.
func (o *Bucket) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	r, err := o.internal.GetObject(ctx, &oss.GetObjectRequest{Bucket: &o.bucket, Key: &key})
	if err != nil {
		var service *oss.ServiceError
		if errors.As(err, &service) && service.StatusCode == 404 && service.Code == "NoSuchKey" {
			return nil, os.ErrNotExist
		}
		return nil, errObject
	}
	return r.Body, nil
}

func (o *Bucket) Remove(ctx context.Context, key string) error {
	_, err := o.internal.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: &o.bucket, Key: &key})
	if err != nil {
		return errObject
	}
	return nil
}

func (o *Bucket) Put(ctx context.Context, key string, src io.Reader, size int64) error {
	h := sha256.New()
	if err := o.upload(ctx, key, io.TeeReader(src, h), size); err != nil {
		return err
	}
	return o.verify(ctx, key, size, h.Sum(nil))
}

func (o *Bucket) upload(ctx context.Context, key string, src io.Reader, size int64) error {
	req := &oss.PutObjectRequest{Bucket: &o.bucket, Key: &key, CacheControl: oss.Ptr("private, no-store"), ContentType: oss.Ptr("application/octet-stream")}
	// OSS rejects response-content-type overrides (0017-00000902). The
	// scratch image has no OS MIME database, so set known media types here.
	ext := strings.ToLower(filepath.Ext(key))
	typ := mediaTypes[ext]
	if ext == ".zip" {
		typ = "application/zip"
	} else if typ == "" {
		typ = mime.TypeByExtension(ext)
	}
	if typ != "" {
		req.ContentType = &typ
	}
	var err error
	if size > 1<<30 {
		uploader := o.internal.NewUploader(func(opts *oss.UploaderOptions) { opts.ParallelNum = 2; opts.PartSize = 16 << 20 })
		_, err = uploader.UploadFrom(ctx, req, src)
	} else {
		req.ContentLength = &size
		req.Body = src
		_, err = o.internal.PutObject(ctx, req)
	}
	if err != nil {
		return errObject
	}
	return nil
}

func (o *Bucket) verify(ctx context.Context, key string, size int64, want []byte) error {
	r, err := o.Get(ctx, key)
	if err != nil {
		return err
	}
	defer r.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(r, size+1))
	if err != nil || n != size || !bytes.Equal(hash.Sum(nil), want) {
		return errors.New("OSS 回读长度或 SHA-256 不匹配")
	}
	return nil
}

// SyncFile inventories a local file, verifies its remote copy, or copies only
// missing objects. Inventory does not require a configured bucket.
func (o *Bucket) SyncFile(ctx context.Context, mode, key string, f *os.File, recordedSize int64) (int64, bool, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, false, errors.New("原件不可用")
	}
	if recordedSize != 0 && info.Size() != recordedSize {
		return 0, false, errors.New("原件长度与记录不符")
	}
	if mode == "inventory" {
		return info.Size(), false, nil
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil || size != info.Size() {
		return 0, false, errors.New("原件读取失败")
	}
	want := h.Sum(nil)
	err = o.verify(ctx, key, size, want)
	if mode != "copy" || !errors.Is(err, os.ErrNotExist) {
		return size, false, err
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return 0, false, err
	}
	// Verify the remote bytes against the pre-upload digest, not a second hash
	// of a possibly changed source.
	if err = o.upload(ctx, key, f, size); err != nil {
		return size, false, err
	}
	if err = o.verify(ctx, key, size, want); err != nil {
		return size, false, err
	}
	return size, true, nil
}
