package main

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"sweet-camp/internal/routetiles"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
)

var stationFile = regexp.MustCompile(`^([1-9]|10)\.(bin|webp)$`)

type tileSigner struct {
	client *oss.Client
	route  map[string]bool
}

func (s *tileSigner) enableRoute() error {
	index, err := assets.ReadFile("static/hl-route-v1.json")
	if err != nil {
		return err
	}
	var ids []string
	if err := json.Unmarshal(index, &ids); err != nil {
		return err
	}
	s.route = make(map[string]bool, len(ids))
	for _, id := range ids {
		s.route[id] = true
	}
	return nil
}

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
	key := "tiles/stations-v2/" + file
	valid := stationFile.MatchString(file)
	if path := r.PathValue("tile"); path != "" {
		id, ext, _ := strings.Cut(path, ".")
		valid = s.route[id] && (ext == "bin" || ext == "webp")
		key = routetiles.Key(path)
	}
	if r.Method != http.MethodGet || !valid {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	bucket := "noel-camp-maps"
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
