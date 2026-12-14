package app

import (
	"errors"
	"os"
	"strings"

	"sweet-camp/internal/routetiles"
	"sweet-camp/internal/storage"
)

func configuredObjects() (*storage.Bucket, *storage.Bucket, error) {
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
	works, err := storage.Open("WORK", bucket, role, os.Getenv("WORK_OSS_DOMAIN"))
	if err != nil {
		return nil, nil, err
	}
	materials, err := storage.Open("ASSET", assets, assetRole, os.Getenv("ASSET_OSS_DOMAIN"))
	if err != nil {
		return nil, nil, err
	}
	if works != nil {
		if bucket == assets || bucket == "noel-camp-maps" || bucket == routetiles.Bucket() {
			return nil, nil, errors.New("作品桶不能与教学资源桶或地图桶共用")
		}
		if strings.EqualFold(works.Origin(), routetiles.Origin()) || (materials != nil && strings.EqualFold(works.Origin(), materials.Origin())) {
			return nil, nil, errors.New("作品域名不能与教学资源或地图共用")
		}
	}
	if materials != nil && assets != routetiles.Bucket() && strings.EqualFold(materials.Origin(), routetiles.Origin()) {
		return nil, nil, errors.New("教学资源与地图分桶时不能使用同一域名")
	}
	return works, materials, nil
}
