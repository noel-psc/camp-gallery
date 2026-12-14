package app

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"

	"sweet-camp/internal/config"
	"sweet-camp/internal/routetiles"
	"sweet-camp/web"
)

var stationFile = regexp.MustCompile(`^([1-9]|10)\.(bin|webp)$`)

type tileSigner struct {
	origin string
	client *oss.Client
	route  map[string]bool
}

func (s *tileSigner) enableRoute() error {
	index, err := web.Files.ReadFile("static/map-route-v1.json")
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

func tileRole() string {
	role := config.Env("WORK_OSS_ROLE", "CampMapsRole")
	if routetiles.Bucket() == os.Getenv("ASSET_OSS_BUCKET") {
		role = config.Env("ASSET_OSS_ROLE", role)
	}
	return config.Env("MAP_OSS_ROLE", role)
}

func newTileSigner() *tileSigner {
	return tilesWithProvider(credentials.NewEcsRoleCredentialsProvider(func(o *credentials.EcsRoleCredentialsProviderOptions) {
		o.RamRole = tileRole()
	}))
}

func tilesWithProvider(provider credentials.CredentialsProvider) *tileSigner {
	origin := routetiles.Origin()
	cfg := oss.LoadDefaultConfig().WithRegion("cn-shanghai").WithEndpoint(origin).
		WithUseCName(true).WithCredentialsProvider(provider)
	return &tileSigner{client: oss.NewClient(cfg), origin: origin}
}

func (s *tileSigner) serve(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	key := routetiles.Prefix() + "tiles/stations-v2/" + file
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
	bucket := routetiles.Bucket()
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
