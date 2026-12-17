package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
)

func buildExifRotatedJPEG(t *testing.T, w, h, orient int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 188, G: 56, B: 52, A: 255})
		}
	}
	var raw bytes.Buffer
	if err := jpeg.Encode(&raw, img, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	b := raw.Bytes()
	app1 := []byte{
		0xFF, 0xE1, 0x00, 0x22,
		'E', 'x', 'i', 'f', 0x00, 0x00,
		'I', 'I', 0x2A, 0x00, 0x08, 0x00, 0x00, 0x00,
		0x01, 0x00,
		0x12, 0x01, 0x03, 0x00, 0x01, 0x00, 0x00, 0x00, byte(orient), 0x00, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
	}
	var out bytes.Buffer
	out.Write(b[:2])
	out.Write(app1)
	out.Write(b[2:])
	return out.Bytes()
}

func buildMinimalWebP() []byte {
	return []byte("RIFF\x0c\x00\x00\x00WEBPVP8 \x00\x00\x00\x00")
}

func buildMinimalMP4() []byte {
	return []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 1, 'i', 's', 'o', 'm', 'a', 'v', 'c', '1'}
}

// Personal submission tests use an ordinary multi-station activity with
// the same group and station IDs as the historical route.
func useStudentSubmissions(t *testing.T, app *App) {
	t.Helper()
	if _, err := app.db.Exec("UPDATE collaborative_sessions SET historical=0 WHERE id=1"); err != nil {
		t.Fatal(err)
	}
}

func newStudentSubmissionSite(t *testing.T) *testSite {
	t.Helper()
	s := newTestSite(t)
	useStudentSubmissions(t, s.app)
	return s
}

func collaborativeDefaultCampaign(t *testing.T, app *App) collaborative.Campaign {
	t.Helper()
	camp, err := collaborative.GetDefaultCampaign(context.Background(), app.db)
	if err != nil {
		t.Fatal(err)
	}
	return camp
}

func collaborativeSeedRoster(t *testing.T, s *testSite, campID int64, count int) []collaborative.Student {
	t.Helper()
	camp, err := collaborative.GetCampaignByID(context.Background(), s.app.db, campID)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for i := 1; i <= count; i++ {
		groupNo := ((i - 1) % camp.GroupCount) + 1
		lines = append(lines, fmt.Sprintf("四年级1班,%03d,红联学生%02d,%d", i, i, groupNo))
	}
	added, _, _, err := collaborative.CommitRoster(context.Background(), s.app.db, campID, strings.Join(lines, "\n"), false)
	if err != nil {
		t.Fatal(err)
	}
	if added != count {
		t.Fatalf("added = %d, want %d", added, count)
	}
	students, err := collaborative.ListStudents(context.Background(), s.app.db, campID)
	if err != nil {
		t.Fatal(err)
	}
	return students
}

func collaborativeUploadMultipart(t *testing.T, client *http.Client, urlStr string, fields map[string]string, fileField, fileName string, fileBytes []byte) (int, map[string]any, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	if fileName != "" {
		fw, err := mw.CreateFormFile(fileField, fileName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(fileBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, urlStr, &buf)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if rid := fields["request_id"]; rid != "" {
		req.Header.Set("X-Upload-ID", rid)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var parsed map[string]any
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, string(raw)
}
