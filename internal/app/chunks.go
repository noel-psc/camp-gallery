package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sweet-camp/internal/access"
)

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
		student, camp, group, ok := s.collaborativeStudentContext(w, r)
		if !ok {
			return "", nil
		}
		if !camp.Editable(s.now()) {
			s.fail(w, r, 403, "上传时间已结束，作品可继续查看，如需补录请联系老师")
			return "", nil
		}
		return fmt.Sprintf("collaborative:%d:%d:%d:%d:%s", camp.ID, student.ID, group.ID, group.StationID, student.Token), s.collaborativeStudentUpload
	default:
		q := r.URL.Query()
		mode := q.Get("mode")
		if q.Get("campaign") == "" || (mode != "student" && mode != "group" && mode != "camp") {
			s.fail(w, r, 400, "请选择活动和上传对象")
			return "", nil
		}
		camp, ok := s.collaborativeAdminUploadCampaign(w, r, mode)
		if !ok {
			return "", nil
		}
		target := collaborativeUploadTarget{Campaign: camp, Scope: mode, IsTeacher: true, RequireBackfillConfirm: camp.Archived}
		if code, msg := s.resolveCollaborativeUploadTarget(r.Context(), &target, q.Get); code != 0 {
			s.fail(w, r, code, msg)
			return "", nil
		}
		var teacher int64
		if staff := access.From(r.Context()); staff != nil {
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
