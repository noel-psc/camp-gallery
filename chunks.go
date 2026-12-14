package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	chunkBytes = 2 << 20
	chunkTTL   = 24 * time.Hour
)

var chunkDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type chunkFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type chunkManifest struct {
	Files  []chunkFile `json:"files"`
	Hashes []string    `json:"hashes"`
}

// Only names, sizes and chunk hashes persist with the partial file. Never store
// student URLs, cookies, CSRF tokens or typed form fields in the resume spool.
type chunkStore struct {
	*App
	mu     sync.Mutex
	active map[string]bool
}

func (a *App) registerChunks() {
	s := &a.chunks
	s.App = a
	s.active = make(map[string]bool)
	a.cleanChunks(context.Background())
	a.mux.HandleFunc("POST /s/{token}/chunks/{op}", s.serve)
	a.mux.HandleFunc("POST /m/{token}/upload/chunks/{op}", s.serve)
	a.mux.HandleFunc("POST /admin/collaborative/upload/chunks/{op}", a.adminOnly(s.serve))
}

func (s *chunkStore) root() string {
	return filepath.Join(s.cfg.DataDir, "uploads", ".chunks")
}

func (a *App) cleanChunks(ctx context.Context) {
	s := &a.chunks
	now := a.now()
	entries, err := os.ReadDir(s.root())
	if err != nil && !os.IsNotExist(err) {
		s.logger.Warn("chunk cleanup unavailable", "error", err)
	}
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		if !entry.IsDir() || !chunkDigest.MatchString(entry.Name()) || !s.claim(entry.Name()) {
			continue
		}
		path := filepath.Join(s.root(), entry.Name())
		info, err := os.Stat(filepath.Join(path, "data"))
		if os.IsNotExist(err) {
			info, err = entry.Info()
		}
		if err == nil && now.Sub(info.ModTime()) >= chunkTTL {
			s.remove(path)
		}
		s.release(entry.Name())
	}
}

func (s *chunkStore) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] {
		return false
	}
	s.active[id] = true
	return true
}

func (s *chunkStore) release(id string) {
	s.mu.Lock()
	delete(s.active, id)
	s.mu.Unlock()
}

func (s *chunkStore) remove(path string) {
	if err := os.RemoveAll(path); err != nil {
		s.logger.Warn("chunk cleanup failed", "error", err)
	}
}

// Re-authorize every request, even status probes. Bind the spool to both the
// uploader and the actual recipient; a changed roster or QR token starts over.
func (s *chunkStore) owner(w http.ResponseWriter, r *http.Request) (string, http.HandlerFunc) {
	switch {
	case strings.HasPrefix(r.URL.Path, "/s/"):
		student, activity, ok := s.studentActivity(w, r)
		if !ok {
			return "", nil
		}
		if !activity.Editable(s.now()) {
			s.fail(w, r, 403, "上传时间已结束，作品可以继续查看")
			return "", nil
		}
		return fmt.Sprintf("individual:%d:%d:%s", activity.ID, student.ID, student.Token), s.upload
	case strings.HasPrefix(r.URL.Path, "/m/"):
		student, camp, group, station, ok := s.collaborativeStudentContext(w, r)
		if !ok {
			return "", nil
		}
		if !camp.Editable(s.now()) {
			s.fail(w, r, 403, "上传时间已结束，作品可继续查看，如需补录请联系老师")
			return "", nil
		}
		return fmt.Sprintf("collaborative:%d:%d:%d:%d:%s", camp.ID, student.ID, group.ID, station.ID, student.Token), s.collaborativeStudentUpload
	default:
		q := r.URL.Query()
		mode := q.Get("mode")
		if q.Get("campaign") == "" || (mode != "student" && mode != "group" && mode != "camp") {
			s.fail(w, r, 400, "请选择活动和上传对象")
			return "", nil
		}
		camp, ok := s.collaborativeAdminCampaignFromQuery(w, r)
		if !ok {
			return "", nil
		}
		target := collaborativeUploadTarget{Campaign: camp, Scope: mode, IsTeacher: true, RequireBackfillConfirm: camp.Archived}
		if code, msg := s.resolveCollaborativeUploadTarget(r.Context(), &target, q.Get); code != 0 {
			s.fail(w, r, code, msg)
			return "", nil
		}
		var teacher int64
		if staff := staffFrom(r.Context()); staff != nil {
			teacher = staff.ID
		}
		return fmt.Sprintf("teacher:%d:%d:%s:%d:%d:%d", teacher, camp.ID, mode, target.StudentID, target.GroupID, target.StationID), s.collaborativeAdminUpload
	}
}

// A browser may switch teacher accounts between requests. Even when both
// accounts selected identical bytes, the previous handle must stop working.
func chunkKey(owner string, manifest []byte) string {
	h := sha256.New()
	_, _ = io.WriteString(h, owner)
	_, _ = h.Write(manifest)
	return hex.EncodeToString(h.Sum(nil))
}

func (s *chunkStore) serve(w http.ResponseWriter, r *http.Request) {
	r.Header.Set("Accept", "application/json")
	if !s.validCSRF(r, r.Header.Get("X-CSRF-Token")) {
		s.fail(w, r, 403, "页面已过期，请刷新后重新选择文件续传")
		return
	}
	owner, upload := s.owner(w, r)
	if upload == nil {
		return
	}
	op := r.PathValue("op")
	direct := s.objects != nil && (op == "sign" || op == "confirm")
	if !direct && op != "status" && op != "part" && op != "finish" {
		s.fail(w, r, 404, "未知的分片操作")
		return
	}
	// The regular handler queues the final replay. Never occupy one of its
	// queue entries while waiting for a second one.
	if op != "finish" {
		select {
		case s.uploadQueue <- struct{}{}:
			defer func() { <-s.uploadQueue }()
		default:
			w.Header().Set("Retry-After", "5")
			s.fail(w, r, 429, "当前上传人数较多，请稍候再试，已选文件会保留")
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.UploadTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Now().Add(s.cfg.UploadTimeout))
	_ = controller.SetWriteDeadline(time.Now().Add(s.cfg.UploadTimeout + time.Minute))
	var m chunkManifest
	var raw []byte
	key := r.Header.Get("X-Upload-Key")
	if op == "status" {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
		if err != nil || json.Unmarshal(body, &m) != nil {
			s.fail(w, r, 400, "分片清单过长或不完整")
			return
		}
		// Use only the canonical manifest, never arbitrary client metadata.
		raw, _ = json.Marshal(m)
		key = chunkKey(owner, raw)
	} else if !chunkDigest.MatchString(key) {
		s.fail(w, r, 400, "分片标识无效")
		return
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(owner+":"+key)))
	if !s.claim(id) {
		w.Header().Set("Retry-After", "2")
		s.fail(w, r, 429, "同一文件正在上传，请稍后重试")
		return
	}
	defer s.release(id)

	dir := filepath.Join(s.root(), id)
	manifestPath := filepath.Join(dir, "manifest")
	dataPath := filepath.Join(dir, "data")
	if op != "status" {
		var err error
		raw, err = os.ReadFile(manifestPath)
		if os.IsNotExist(err) {
			s.fail(w, r, 409, "未找到本次上传，请重新选择文件续传")
			return
		}
		if err != nil {
			s.internal(w, r, err)
			return
		}
		if chunkKey(owner, raw) != key || json.Unmarshal(raw, &m) != nil {
			s.remove(dir)
			s.fail(w, r, 409, "分片清单不完整，请重新提交")
			return
		}
	}
	if len(m.Files) == 0 || len(m.Files) > maxPersonalFiles {
		s.fail(w, r, 400, "分片文件清单无效")
		return
	}
	var total int64
	for _, file := range m.Files {
		if file.Size <= 0 || file.Name == "" || len(file.Name) > 1024 || strings.ContainsAny(file.Name, "\x00\r\n") {
			s.fail(w, r, 400, "文件为空或文件名无效")
			return
		}
		if file.Size > s.cfg.MaxUploadBytes-total {
			s.fail(w, r, 413, "本次上传大小超过服务器上限，请压缩或分批上传")
			return
		}
		total += file.Size
	}
	if int64(len(m.Hashes)) != (total+chunkBytes-1)/chunkBytes {
		s.fail(w, r, 400, "分片数量不正确")
		return
	}
	for _, sum := range m.Hashes {
		if !chunkDigest.MatchString(sum) {
			s.fail(w, r, 400, "分片校验码无效")
			return
		}
	}
	var offset int64
	info, err := os.Stat(dataPath)
	if err == nil {
		offset = info.Size()
		if s.now().Sub(info.ModTime()) >= chunkTTL {
			s.remove(dir)
			if op != "status" {
				s.fail(w, r, 409, "上传已过期，请重新提交")
				return
			}
			offset = 0
		} else if offset < total {
			// A process exit midway through a write never confirms a partial part.
			offset -= offset % chunkBytes
		}
	} else if !os.IsNotExist(err) {
		s.internal(w, r, err)
		return
	}
	if op == "status" {
		if offset == 0 {
			release, err := s.reserveDisk(int64(len(raw)))
			if err != nil {
				s.fail(w, r, 507, err.Error())
				return
			}
			defer release()
			if err = os.MkdirAll(dir, 0700); err == nil {
				err = os.WriteFile(manifestPath, raw, 0600)
			}
			if err != nil {
				s.remove(dir)
				s.internal(w, r, err)
				return
			}
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": key, "offset": offset, "session": id, "direct": s.objects != nil})
		return
	}
	if op == "part" || direct {
		s.appendPart(w, r, id, dataPath, m.Hashes, offset, total)
		return
	}
	if offset != total {
		s.fail(w, r, 409, "文件尚未传输完成，请重试续传")
		return
	}
	s.finish(w, r, upload, dir, m, total)
}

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
			url, err := s.objects.signedPart(ctx, staging, size, digest)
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
		source, err = s.objects.get(ctx, staging)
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
			if err := s.objects.remove(cleanup, staging); err != nil {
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
type chunkReplay struct{}

func (a *App) requestUploadBudget(r *http.Request) *byteBudget {
	if r.Context().Value(chunkReplay{}) != nil {
		return nil
	}
	return a.uploadBudget
}

type chunkResponse struct {
	http.ResponseWriter
	status int
}

func (w *chunkResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *chunkResponse) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (s *chunkStore) finish(w http.ResponseWriter, r *http.Request, upload http.HandlerFunc, dir string, m chunkManifest, total int64) {
	id := r.Header.Get("X-Upload-ID")
	var fields map[string]string
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
	if err != nil || !requestPattern.MatchString(id) || json.Unmarshal(raw, &fields) != nil {
		s.fail(w, r, 400, "表单过长或上传标识无效")
		return
	}
	file, err := os.Open(filepath.Join(dir, "data"))
	if err != nil {
		s.internal(w, r, err)
		return
	}
	defer file.Close()
	// Buffer only multipart framing. Section readers splice the original bytes
	// into the stream without making an extra full-sized copy of the upload.
	var framing bytes.Buffer
	mw := multipart.NewWriter(&framing)
	_ = mw.WriteField("csrf", r.Header.Get("X-CSRF-Token"))
	_ = mw.WriteField("request_id", id)
	for _, name := range []string{"title", "article", "student_number", "batch_id", "body", "auto_draft"} {
		if value := fields[name]; value != "" {
			_ = mw.WriteField(name, value)
		}
	}
	q := r.URL.Query()
	for _, name := range []string{"student_id", "group_id", "backfill_confirm"} {
		if value := q.Get(name); value != "" {
			_ = mw.WriteField(name, value)
		}
	}
	readers := make([]io.Reader, 0, len(m.Files)*2+1)
	var offset int64
	var start int
	for _, f := range m.Files {
		_, _ = mw.CreateFormFile("files", f.Name)
		readers = append(readers, bytes.NewReader(framing.Bytes()[start:]), io.NewSectionReader(file, offset, f.Size))
		start = framing.Len()
		offset += f.Size
	}
	_ = mw.Close()
	readers = append(readers, bytes.NewReader(framing.Bytes()[start:]))
	r = r.WithContext(context.WithValue(r.Context(), chunkReplay{}, true))
	r.Body = io.NopCloser(io.MultiReader(readers...))
	r.ContentLength = total + int64(framing.Len())
	r.Header.Set("Content-Type", mw.FormDataContentType())
	response := &chunkResponse{ResponseWriter: w}
	upload(response, r)
	if response.status == http.StatusOK || response.status == http.StatusBadRequest || response.status == http.StatusRequestEntityTooLarge {
		s.remove(dir)
	}
}
