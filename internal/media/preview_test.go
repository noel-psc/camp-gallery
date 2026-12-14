package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"
)

func TestLargePNG(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, 4096, 4096))); err != nil {
		t.Fatal(err)
	}
	src, err := Decode(bytes.NewReader(data.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = src.WriteJPEG(&out, 480); err != nil {
		t.Fatal(err)
	}
	cfg, err := jpeg.DecodeConfig(&out)
	if err != nil || cfg.Width != 480 || cfg.Height != 480 {
		t.Fatal(cfg, err)
	}
}

func TestRejectUnsafeFramesBeforeDecode(t *testing.T) {
	var data bytes.Buffer
	if err := jpeg.Encode(&data, image.NewGray(image.Rect(0, 0, 8, 8)), nil); err != nil {
		t.Fatal(err)
	}
	start := bytes.Index(data.Bytes(), []byte{0xff, 0xc0})
	if start < 0 {
		t.Fatal("no JPEG frame")
	}
	for _, tc := range []struct {
		w, h   uint16
		marker byte
	}{{12001, 100, 0xc0}, {8001, 6000, 0xc0}, {8192, 5464, 0xc2}} {
		frame := bytes.Clone(data.Bytes())
		frame[start+1] = tc.marker
		binary.BigEndian.PutUint16(frame[start+5:], tc.h)
		binary.BigEndian.PutUint16(frame[start+7:], tc.w)
		if _, err := Decode(bytes.NewReader(frame)); err == nil || !strings.Contains(err.Error(), "safety limit") {
			t.Errorf("frame %+v: %v", tc, err)
		}
	}
	if _, err := Decode(bytes.NewReader(data.Bytes()[:start])); err == nil {
		t.Fatal("accepted truncated file")
	}
}
