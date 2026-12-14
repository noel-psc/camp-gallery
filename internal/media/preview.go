package media

import (
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	_ "image/png"
	"io"
)

// The single preview worker can spend up to 192 MiB on ordinary 8-bit
// rasters. Progressive JPEG coefficients and 16-bit PNG need more memory
// per pixel, so those encodings retain the original, lower ceiling.
const maxPixels = 16_000_000
const maxSide = 12000

func ordinaryRaster(r io.ReadSeeker, format string) bool {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return false
	}
	if format == "png" {
		var header [25]byte
		_, err := io.ReadFull(r, header[:])
		return err == nil && header[24] <= 8
	}
	if format != "jpeg" {
		return false
	}
	var marker [2]byte
	if _, err := io.ReadFull(r, marker[:]); err != nil {
		return false
	}
	// Only skip metadata. Unknown marker sequences do not qualify for
	// the larger budget, even if a decoder could recover the image.
	for range 128 {
		if _, err := io.ReadFull(r, marker[:]); err != nil || marker[0] != 0xff {
			return false
		}
		m := marker[1]
		if _, err := io.ReadFull(r, marker[:]); err != nil {
			return false
		}
		size := int64(binary.BigEndian.Uint16(marker[:])) - 2
		if size < 0 {
			return false
		}
		if m == 0xc0 {
			var frame [6]byte
			_, err := io.ReadFull(r, frame[:])
			return err == nil && frame[0] == 8 && (frame[5] == 1 || frame[5] == 3)
		}
		if (m < 0xe0 || m > 0xef) && m != 0xfe && m != 0xdb && m != 0xc4 && m != 0xdd {
			return false
		}
		if _, err := r.Seek(size, io.SeekCurrent); err != nil {
			return false
		}
	}
	return false
}

type Source struct {
	pixels      image.Image
	orientation int
}

func Decode(file io.ReadSeeker) (*Source, error) {
	cfg, format, err := image.DecodeConfig(file)
	if err != nil {
		return nil, err
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxSide || cfg.Height > maxSide || pixels > 48_000_000 || (pixels > maxPixels && !ordinaryRaster(file, format)) {
		return nil, errors.New("image dimensions exceed thumbnail decode safety limit")
	}
	orient := 1
	if format == "jpeg" {
		orient = JPEGOrientation(file)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(file)
	if err != nil {
		return nil, err
	}
	return &Source{src, orient}, nil
}

func (s *Source) WriteJPEG(out io.Writer, side int) error {
	src := s.pixels
	srcW, srcH := src.Bounds().Dx(), src.Bounds().Dy()
	dstW, dstH := srcW, srcH
	if dstW > side || dstH > side {
		if dstW >= dstH {
			dstW = side
			dstH = max(1, srcH*side/srcW)
		} else {
			dstH = side
			dstW = max(1, srcW*side/srcH)
		}
	}
	oriented := applyExifOrientation(downscaleNRGBA(src, dstW, dstH), s.orientation)

	return jpeg.Encode(out, oriented, &jpeg.Options{Quality: 82})
}

func sampleNRGBAPixel(src image.Image, x, y int) color.NRGBA {
	switch img := src.(type) {
	case *image.NRGBA:
		off := img.PixOffset(x, y)
		return color.NRGBA{R: img.Pix[off], G: img.Pix[off+1], B: img.Pix[off+2], A: img.Pix[off+3]}
	case *image.RGBA:
		c := img.RGBAAt(x, y)
		if c.A == 255 {
			return color.NRGBA{R: c.R, G: c.G, B: c.B, A: 255}
		}
		if c.A == 0 {
			return color.NRGBA{}
		}
		return color.NRGBA{
			R: uint8(min(255, int(c.R)*255/int(c.A))),
			G: uint8(min(255, int(c.G)*255/int(c.A))),
			B: uint8(min(255, int(c.B)*255/int(c.A))),
			A: c.A,
		}
	case *image.YCbCr:
		yi := img.YOffset(x, y)
		ci := img.COffset(x, y)
		r, g, b := color.YCbCrToRGB(img.Y[yi], img.Cb[ci], img.Cr[ci])
		return color.NRGBA{R: r, G: g, B: b, A: 255}
	default:
		return color.NRGBAModel.Convert(src.At(x, y)).(color.NRGBA)
	}
}

func downscaleNRGBA(src image.Image, dstW, dstH int) *image.NRGBA {
	b := src.Bounds()
	srcW, srcH := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*float64(srcH)/float64(dstH) - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := min(y0+1, srcH-1)
		fy := sy - float64(y0)
		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*float64(srcW)/float64(dstW) - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := min(x0+1, srcW-1)
			fx := sx - float64(x0)

			c00 := sampleNRGBAPixel(src, b.Min.X+x0, b.Min.Y+y0)
			c10 := sampleNRGBAPixel(src, b.Min.X+x1, b.Min.Y+y0)
			c01 := sampleNRGBAPixel(src, b.Min.X+x0, b.Min.Y+y1)
			c11 := sampleNRGBAPixel(src, b.Min.X+x1, b.Min.Y+y1)

			w00 := (1 - fx) * (1 - fy)
			w10 := fx * (1 - fy)
			w01 := (1 - fx) * fy
			w11 := fx * fy

			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(float64(c00.R)*w00 + float64(c10.R)*w10 + float64(c01.R)*w01 + float64(c11.R)*w11 + 0.5),
				G: uint8(float64(c00.G)*w00 + float64(c10.G)*w10 + float64(c01.G)*w01 + float64(c11.G)*w11 + 0.5),
				B: uint8(float64(c00.B)*w00 + float64(c10.B)*w10 + float64(c01.B)*w01 + float64(c11.B)*w11 + 0.5),
				A: uint8(float64(c00.A)*w00 + float64(c10.A)*w10 + float64(c01.A)*w01 + float64(c11.A)*w11 + 0.5),
			})
		}
	}
	return dst
}

func applyExifOrientation(img *image.NRGBA, orient int) *image.NRGBA {
	if orient <= 1 || orient > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dstW, dstH := w, h
	if orient >= 5 {
		dstW, dstH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orient {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.SetNRGBA(dx, dy, img.NRGBAAt(x, y))
		}
	}
	return dst
}
