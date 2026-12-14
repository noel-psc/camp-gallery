package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (s *chunkStore) appendPart(w http.ResponseWriter, r *http.Request, id, path string, hashes []string, offset, total int64) {
	start, err := strconv.ParseInt(r.Header.Get("X-Upload-Offset"), 10, 64)
	if err != nil || start != offset || offset >= total {
		s.fail(w, r, 409, "上传进度已变化，请重试续传")
		return
	}
	size := min(int64(chunkBytes), total-offset)
	digest := hashes[offset/chunkBytes]
	ctx := r.Context()
	var staging string
	if r.PathValue("op") == "part" {
		if r.ContentLength != size {
			s.fail(w, r, 400, "分片长度不正确")
			return
		}
	} else {
		// Derive the same opaque key on every retry. The browser never chooses
		// what the server reads or deletes, even across concurrent uploads.
		staging = fmt.Sprintf("staging/%x", sha256.Sum256([]byte(id+":"+strconv.FormatInt(offset, 10))))
		if r.PathValue("op") == "sign" {
			url, err := s.objects.SignedPart(ctx, staging, size, digest)
			if err != nil {
				s.fail(w, r, 503, "暂时无法连接上传服务，请稍后重试续传")
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, 200, map[string]any{"ok": true, "url": url})
			return
		}
	}
	if total > 15<<20 && !strings.HasPrefix(r.URL.Path, "/s/") {
		select {
		case s.largeUploadSlots <- struct{}{}:
			defer func() { <-s.largeUploadSlots }()
		case <-ctx.Done():
			s.fail(w, r, 408, "等待上传超时，请稍后重试")
			return
		}
	}
	select {
	case s.uploadSlots <- struct{}{}:
		defer func() { <-s.uploadSlots }()
	case <-ctx.Done():
		s.fail(w, r, 408, "等待上传超时，请稍后重试")
		return
	}
	s.activeUploads.Add(1)
	defer s.activeUploads.Add(-1)
	release, err := s.reserveDisk(size)
	if err != nil {
		s.fail(w, r, 507, err.Error())
		return
	}
	defer release()
	source := r.Body
	if staging != "" {
		source, err = s.objects.Get(ctx, staging)
		if errors.Is(err, os.ErrNotExist) {
			s.fail(w, r, 409, "未收到分片，请重试续传")
			return
		}
		if err != nil {
			s.fail(w, r, 503, "暂时无法读取分片，请稍后重试续传")
			return
		}
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if err := s.objects.Remove(cleanup, staging); err != nil {
				s.logger.Warn("staged chunk cleanup failed")
			}
		}()
		defer source.Close()
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	defer file.Close()
	hash := sha256.New()
	input := pacedReader{ctx: ctx, reader: http.MaxBytesReader(w, source, size), budget: s.uploadBudget}
	// File length is the checkpoint. Hold back the last byte until the digest
	// matches so a crash cannot turn an unverified part into a committed one.
	out := io.NewOffsetWriter(file, offset)
	n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(input, size-1))
	var last [1]byte
	if err == nil && n == size-1 {
		_, err = io.ReadFull(input, last[:])
		_, _ = hash.Write(last[:])
		if err == nil && staging != "" {
			// Require EOF: a matching prefix of an oversized object is not a part.
			var extra [1]byte
			if _, tailErr := io.ReadFull(input, extra[:]); tailErr != io.EOF {
				err = io.ErrUnexpectedEOF
			}
		}
	}
	if err == nil && n == size-1 && hex.EncodeToString(hash.Sum(nil)) == digest {
		if _, err = out.Write(last[:]); err == nil {
			err = file.Sync()
		}
		if err == nil {
			writeJSON(w, 200, map[string]any{"ok": true, "offset": offset + size})
			return
		}
	}
	if truncateErr := file.Truncate(offset); truncateErr != nil {
		s.remove(filepath.Dir(path))
		s.internal(w, r, truncateErr)
		return
	}
	switch {
	case errors.Is(err, syscall.ENOSPC):
		s.fail(w, r, 507, "存储空间已满，请联系老师")
	case ctx.Err() != nil:
		s.fail(w, r, 408, "上传等待超时，请检查网络后重试")
	default:
		s.fail(w, r, 400, "分片不完整或校验失败，请重试续传")
	}
}

// The receiver already charged the network bytes. Keep all other limits,
// validation, batch accounting, idempotency and publication in the form handler.
