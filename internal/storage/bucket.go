package storage

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

type Bucket struct {
	bucket, origin   string
	internal, public *oss.Client
}

var errObject = errors.New("对象存储操作失败")
var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)

var mediaHost = regexp.MustCompile(`^([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}$`)

func ValidMediaHost(host string) bool {
	return len(host) <= 253 && mediaHost.MatchString(host)
}

// Open returns nil for an unconfigured bucket. The prefix identifies the
// environment variables in configuration errors.
func Open(prefix, bucket, role, host string) (*Bucket, error) {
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
		if !ValidMediaHost(host) {
			return nil, fmt.Errorf("%s_OSS_DOMAIN 必须为已绑定的域名", prefix)
		}
		origin = "https://" + host
		public.WithEndpoint(origin).WithUseCName(true)
	}
	return &Bucket{bucket: bucket, origin: origin, internal: oss.NewClient(config().WithUseInternalEndpoint(true)), public: oss.NewClient(public)}, nil
}

// WithClient uses one preconfigured endpoint for storage and signing.
func WithClient(bucket, origin string, client *oss.Client) *Bucket {
	return &Bucket{bucket: bucket, origin: origin, internal: client, public: client}
}

func (o *Bucket) Origin() string { return o.origin }

func (o *Bucket) CheckPrivate() error {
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
