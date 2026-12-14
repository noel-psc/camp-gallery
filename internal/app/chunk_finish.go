package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
)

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
