package app

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

func TestLargeCameraPreview(t *testing.T) {
	s := newTestSite(t)
	prefix := testWorkPrefix(t, s.app, "individual", 1)
	filename := "large.jpg"
	var original bytes.Buffer
	if err := jpeg.Encode(&original, image.NewYCbCr(image.Rect(0, 0, 8192, 5464), image.YCbCrSubsampleRatio420), nil); err != nil {
		t.Fatal(err)
	}
	path := prefix.key(workFile{name: filename})
	if err := s.app.files.MkdirAll(prefix.key(workFile{}), 0700); err != nil {
		t.Fatal(err)
	}
	if err := s.app.files.WriteFile(path, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	small, large, err := s.app.generatePreviewVariants(t.Context(), prefix, filename)
	if err != nil {
		t.Fatal(err)
	}
	for name, side := range map[string]int{small: 480, large: 1280} {
		data, err := s.app.files.ReadFile(prefix.key(workFile{name, true}))
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
		if err != nil || cfg.Width != side || cfg.Height != 5464*side/8192 {
			t.Fatalf("preview %d: %dx%d, %v", side, cfg.Width, cfg.Height, err)
		}
	}
	data, err := s.app.files.ReadFile(path)
	if err != nil || !bytes.Equal(data, original.Bytes()) {
		t.Fatalf("original changed: %v", err)
	}
}
