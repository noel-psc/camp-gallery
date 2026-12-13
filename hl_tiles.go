package main

import (
	"context"
	"net/http"
	"regexp"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

var stationFile = regexp.MustCompile(`^([1-9]|10)\.(bin|webp)$`)

type tileSigner struct{ client *oss.Client }

func newTileSigner() *tileSigner {
	return tilesWithProvider(credentials.NewEcsRoleCredentialsProvider(func(o *credentials.EcsRoleCredentialsProviderOptions) {
		o.RamRole = "CampMapsRole"
	}))
}

func tilesWithProvider(provider credentials.CredentialsProvider) *tileSigner {
	cfg := oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint("https://maps.noel-psc.cn").
		WithUseCName(true).WithCredentialsProvider(provider)
	return &tileSigner{client: oss.NewClient(cfg)}
}

func (s *tileSigner) serve(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if r.Method != http.MethodGet || !stationFile.MatchString(file) {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	bucket, key := "noel-camp-maps", "tiles/stations-v1/"+file
	link, err := s.client.Presign(ctx, &oss.GetObjectRequest{
		Bucket: &bucket, Key: &key,
	}, func(o *oss.PresignOptions) { o.Expires = 5 * time.Minute })
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Location", link.URL)
	w.WriteHeader(http.StatusFound)
}
