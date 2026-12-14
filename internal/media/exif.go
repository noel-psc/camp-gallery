package media

import (
	"bytes"
	"encoding/binary"
	"io"
)

// readJPEGExifOrientation parses TIFF Orientation tag 0x0112 from JPEG APP1.
func JPEGOrientation(r io.ReadSeeker) int {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 1
	}
	var soi [2]byte
	if _, err := io.ReadFull(r, soi[:]); err != nil || soi[0] != 0xFF || soi[1] != 0xD8 {
		return 1
	}
	for segments := 0; segments < 32; segments++ {
		var marker [2]byte
		if _, err := io.ReadFull(r, marker[:]); err != nil {
			return 1
		}
		for marker[0] == 0xFF && marker[1] == 0xFF {
			if _, err := io.ReadFull(r, marker[1:]); err != nil {
				return 1
			}
		}
		if marker[0] != 0xFF || marker[1] == 0xDA || marker[1] == 0xD9 {
			return 1
		}
		var lenBuf [2]byte
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(lenBuf[:])) - 2
		if segLen <= 0 || segLen > 65535 {
			return 1
		}
		if marker[1] == 0xE1 {
			data := make([]byte, segLen)
			if _, err := io.ReadFull(r, data); err != nil {
				return 1
			}
			if orient := parseExifAPP1Orientation(data); orient > 0 {
				return orient
			}
			continue
		}
		if _, err := r.Seek(int64(segLen), io.SeekCurrent); err != nil {
			return 1
		}
	}
	return 1
}

func parseExifAPP1Orientation(data []byte) int {
	if len(data) < 14 || !bytes.Equal(data[:6], []byte("Exif\x00\x00")) {
		return 0
	}
	tiff := data[6:]
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 0
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 0
	}
	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 0
	}
	count := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	for i := 0; i < count; i++ {
		entryOffset := ifdOffset + 2 + i*12
		if entryOffset+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[entryOffset : entryOffset+2])
		if tag == 0x0112 {
			typ := order.Uint16(tiff[entryOffset+2 : entryOffset+4])
			cnt := order.Uint32(tiff[entryOffset+4 : entryOffset+8])
			if typ == 3 && cnt == 1 {
				val := int(order.Uint16(tiff[entryOffset+8 : entryOffset+10]))
				if val >= 1 && val <= 8 {
					return val
				}
			}
			return 1
		}
	}
	return 1
}
