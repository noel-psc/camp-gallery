package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sweet-camp/internal/routetiles"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

type workObjects struct {
	bucket, origin   string
	internal, public *oss.Client
}

var errObject = errors.New("对象存储操作失败")
var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

func validMediaHost(host string) bool {
	return len(host) <= 253 && regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}$`).MatchString(host)
}

func configuredObjects() (*workObjects, *workObjects, error) {
	bucket, role := os.Getenv("WORK_OSS_BUCKET"), os.Getenv("WORK_OSS_ROLE")
	assets, assetRole := os.Getenv("ASSET_OSS_BUCKET"), os.Getenv("ASSET_OSS_ROLE")
	if bucket == "" && assets == "" && role != "" {
		return nil, nil, errors.New("配置 WORK_OSS_ROLE 时需指定作品桶或教学资源桶")
	}
	if assets == "" && assetRole != "" {
		return nil, nil, errors.New("配置 ASSET_OSS_ROLE 时需指定 ASSET_OSS_BUCKET")
	}
	if assetRole == "" {
		assetRole = role
	}
	works, err := newObjectBucket("WORK", bucket, role, os.Getenv("WORK_OSS_DOMAIN"))
	if err != nil {
		return nil, nil, err
	}
	materials, err := newObjectBucket("ASSET", assets, assetRole, os.Getenv("ASSET_OSS_DOMAIN"))
	if err != nil {
		return nil, nil, err
	}
	if works != nil {
		if bucket == assets || bucket == "noel-camp-maps" || bucket == routetiles.Bucket() {
			return nil, nil, errors.New("作品桶不能与教学资源桶或地图桶共用")
		}
		if strings.EqualFold(works.origin, routetiles.Origin()) || (materials != nil && strings.EqualFold(works.origin, materials.origin)) {
			return nil, nil, errors.New("作品域名不能与教学资源或地图共用")
		}
	}
	if materials != nil && assets != routetiles.Bucket() && strings.EqualFold(materials.origin, routetiles.Origin()) {
		return nil, nil, errors.New("教学资源与地图分桶时不能使用同一域名")
	}
	return works, materials, nil
}

func newObjectBucket(prefix, bucket, role, host string) (*workObjects, error) {
	if bucket == "" && host == "" {
		return nil, nil
	}
	if !bucketName.MatchString(bucket) {
		return nil, fmt.Errorf("请配置有效的 %s_OSS_BUCKET", prefix)
	}
	if role == "" || strings.TrimSpace(role) != role {
		return nil, fmt.Errorf("请配置有效的 %s_OSS_ROLE", prefix)
	}
	provider := credentials.NewEcsRoleCredentialsProvider(func(o *credentials.EcsRoleCredentialsProviderOptions) { o.RamRole = role })
	config := func() *oss.Config {
		return oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithCredentialsProvider(provider)
	}
	origin := "https://" + bucket + ".oss-cn-shanghai.aliyuncs.com"
	public := config().WithAdditionalHeaders([]string{"content-length"})
	if host != "" {
		if !validMediaHost(host) {
			return nil, fmt.Errorf("%s_OSS_DOMAIN 必须为已绑定的域名", prefix)
		}
		origin = "https://" + host
		public.WithEndpoint(origin).WithUseCName(true)
	}
	return &workObjects{bucket: bucket, origin: origin, internal: oss.NewClient(config().WithUseInternalEndpoint(true)), public: oss.NewClient(public)}, nil
}

// Never return SDK errors: they can contain request credentials or signed URLs.
func (o *workObjects) get(ctx context.Context, key string) (io.ReadCloser, error) {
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
func (o *workObjects) checkPrivate() error {
	if o == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	result, err := o.internal.GetBucketAcl(ctx, &oss.GetBucketAclRequest{Bucket: &o.bucket})
	if err != nil || result.ACL == nil || *result.ACL != "private" {
		return errors.New("无法确认桶 " + o.bucket + " 为私有读写，停止操作")
	}
	return nil
}
func (o *workObjects) remove(ctx context.Context, key string) error {
	_, err := o.internal.DeleteObject(ctx, &oss.DeleteObjectRequest{Bucket: &o.bucket, Key: &key})
	if err != nil {
		return errObject
	}
	return nil
}
func (o *workObjects) put(ctx context.Context, key string, src io.Reader, size int64) error {
	h := sha256.New()
	if err := o.upload(ctx, key, io.TeeReader(src, h), size); err != nil {
		return err
	}
	return o.verify(ctx, key, size, h.Sum(nil))
}
func (o *workObjects) upload(ctx context.Context, key string, src io.Reader, size int64) error {
	req := &oss.PutObjectRequest{Bucket: &o.bucket, Key: &key, CacheControl: oss.Ptr("private, no-store"), ContentType: oss.Ptr("application/octet-stream")}
	// OSS rejects response-content-type overrides (0017-00000902). The
	// scratch image has no OS MIME database, so set known media types here.
	ext := extension(key)
	typ := collaborativeMimeByExt[ext]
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
func (o *workObjects) verify(ctx context.Context, key string, size int64, want []byte) error {
	r, err := o.get(ctx, key)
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
func (o *workObjects) sign(ctx context.Context, request any, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > time.Hour {
		return "", errObject
	}
	link, err := o.public.Presign(ctx, request, func(p *oss.PresignOptions) { p.Expires = ttl })
	if err != nil {
		return "", errObject
	}
	return link.URL, nil
}
func (o *workObjects) signedGet(ctx context.Context, key, filename string, download bool, ttl time.Duration) (string, error) {
	mode := "inline"
	if download {
		mode = "attachment"
	}
	disposition := mime.FormatMediaType(mode, map[string]string{"filename": filename})
	return o.sign(ctx, &oss.GetObjectRequest{Bucket: &o.bucket, Key: &key, ResponseContentDisposition: &disposition, ResponseCacheControl: oss.Ptr("private, no-store")}, ttl)
}
func (o *workObjects) signedHead(ctx context.Context, key string, ttl time.Duration) (string, error) {
	return o.sign(ctx, &oss.HeadObjectRequest{Bucket: &o.bucket, Key: &key}, ttl)
}
func (o *workObjects) signedPart(ctx context.Context, key string, size int64, sha256hex string) (string, error) {
	if !strings.HasPrefix(key, "staging/") || size <= 0 || size > 2<<20 || len(sha256hex) != 64 {
		return "", errObject
	}
	return o.sign(ctx, &oss.PutObjectRequest{Bucket: &o.bucket, Key: &key, ContentLength: &size, ContentType: oss.Ptr("application/octet-stream")}, 5*time.Minute)
}
func (a *App) mirrorWork(ctx context.Context, key string) error {
	if a.objects == nil {
		return nil
	}
	f, err := a.files.Open(key)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	return a.objects.put(ctx, key, f, st.Size())
}
func (a *App) discardObject(bucket *workObjects, key string) bool {
	if bucket == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if bucket.remove(ctx, key) != nil {
		a.logger.Warn("private object cleanup failed")
		return false
	}
	return true
}

type workPrefix string

func sessionWorkPrefix(projectID, sessionNo int64) workPrefix {
	return workPrefix(fmt.Sprintf("projects/%06d/sessions/%06d/", projectID, sessionNo))
}

// Resolve once per batch, outside transactions and before any remote I/O.
func (a *App) workPrefix(ctx context.Context, scope string, id int64) (workPrefix, error) {
	var projectID, sessionNo int64
	err := a.db.QueryRowContext(ctx, `SELECT project_id,session_no FROM project_sessions
 WHERE kind=? AND activity_id=?`, scope, id).Scan(&projectID, &sessionNo)
	if err != nil {
		return "", fmt.Errorf("查询作品所属项目和期次失败：%w", err)
	}
	return sessionWorkPrefix(projectID, sessionNo), nil
}

// Originals and legacy single-size previews need not have distinctive suffixes.
type workFile struct {
	name    string
	preview bool
}

func workFiles(original, preview string) [3]workFile {
	return [3]workFile{{original, false}, {preview, true}, {collaborativePreviewLargeName(preview), true}}
}

func (p workPrefix) key(file workFile) string {
	if file.preview {
		return string(p) + "previews/" + file.name
	}
	return string(p) + "originals/" + file.name
}

// Publish without replacing an existing file. The request owns the staging
// link until it exits; after a crash the journal distinguishes committed work.
func (a *App) publishStagedWork(ctx context.Context, prefix workPrefix, name, path string) error {
	src, err := filepath.Rel(a.files.Name(), path)
	if err != nil {
		return err
	}
	key := prefix.key(workFile{name: name})
	if err := a.files.Link(src, key); err != nil {
		return err
	}
	if err := a.mirrorWork(ctx, key); err != nil {
		a.discardWork(key)
		return err
	}
	return nil
}

func (a *App) discardWork(key string) bool {
	removed := a.discardObject(a.objects, key)
	if err := a.files.Remove(key); err != nil && !os.IsNotExist(err) {
		a.logger.Warn("orphan work cleanup failed", "file", key, "error", err)
		return false
	}
	return removed
}
