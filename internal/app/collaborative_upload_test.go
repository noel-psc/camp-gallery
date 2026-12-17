package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"sweet-camp/internal/collaborative"
	"sweet-camp/internal/identity"
)

func TestCollaborativeUploadNoteRetryAcrossEncodings(t *testing.T) {
	s := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	students := collaborativeSeedRoster(t, s, camp.ID, 2)
	path := "/m/" + students[0].Token + "/upload"
	post := func(values url.Values, header string, status int) map[string]any {
		t.Helper()
		values.Set("csrf", s.csrf)
		req, err := http.NewRequest(http.MethodPost, s.server.URL+path, strings.NewReader(values.Encode()))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Upload-ID", header)
		resp, err := s.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || resp.StatusCode != status {
			t.Fatalf("form response: status %d, want %d, decode error: %v", resp.StatusCode, status, err)
		}
		return body
	}
	id := identity.Token()
	values := url.Values{"body": {"第一行\r\n第二行"}}
	for _, test := range []struct{ request, header string }{{"", ""}, {"short", ""}, {id, identity.Token()}} {
		values.Set("request_id", test.request)
		result := post(values, test.header, 400)
		if result["field"] != "request_id" || result["ok"] != false || result["retryable"] != false {
			t.Fatal("malformed or inconsistent request identifier must require correction")
		}
	}
	values.Set("request_id", id)
	values.Set("batch_id", "short")
	if post(values, id, 400)["field"] != "batch_id" {
		t.Fatal("invalid batch identifier was ignored")
	}
	values.Del("batch_id")
	result := post(values, id, 200)
	asset := result["assets"].([]any)[0].(map[string]any)
	if result["ok"] != true || len(asset) != 1 || asset["ID"] == nil {
		t.Fatal("upload response must not expose internal asset data")
	}
	fields := map[string]string{"request_id": id, "csrf": s.csrf, "body": "第一行\n第二行"}
	status, retry, _ := collaborativeUploadMultipart(t, s.client, s.server.URL+path, fields, "", "", nil)
	if status != 200 || retry["assets"].([]any)[0].(map[string]any)["ID"] != asset["ID"] {
		t.Fatal("multipart retry must reuse the form submission")
	}
	values.Set("body", "另一份文字")
	if conflict := post(values, id, 409); conflict["code"] != "conflict" || conflict["field"] != "request_id" {
		t.Fatal("changing a saved reflection must conflict")
	}
	path = "/m/" + students[1].Token + "/upload"
	post(values, id, 409)
	values.Set("request_id", identity.Token())
	values.Set("batch_id", id)
	post(values, "", 409)
	assets, err := collaborative.ListAssets(context.Background(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 1 || assets[0].StudentID != students[0].ID || assets[0].Body != fields["body"] {
		t.Fatal("retry duplicated a note, changed its content or moved it to a different student")
	}
}

func TestCollaborativeDocumentQuotaIndependentOfMediaLimits(t *testing.T) {
	camp := collaborative.Campaign{MaxSubmitImages: 1, MaxSubmitVideos: 1, MaxSubmitMB: 1}
	var quota collaborativeBatchQuota
	for i := range 100 {
		if err := quota.add(camp, "doc", 1024); err != nil {
			t.Fatalf("document %d: %v", i+1, err)
		}
	}
	if err := quota.add(camp, "note", 0); err != nil {
		t.Fatal(err)
	}
	if err := quota.add(camp, "image", 1024); err == nil {
		t.Fatal("mixed batch exceeded total file limit")
	}
}

func TestCollaborativeUploadBatchQuotaAndFileRetry(t *testing.T) {
	s := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	endpoint := s.server.URL + "/m/" + student.Token + "/upload"
	if _, err := s.app.db.Exec("UPDATE collaborative_sessions SET max_submit_images=1 WHERE id=?", camp.ID); err != nil {
		t.Fatal(err)
	}
	// A native form has no batch_id, but the whole selection must still fit.
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	_ = writer.WriteField("csrf", s.csrf)
	_ = writer.WriteField("request_id", identity.Token())
	for _, name := range []string{"a.png", "b.png"} {
		file, err := writer.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write(tinyPNG)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	resp, err := s.client.Post(endpoint, writer.FormDataContentType(), &buf)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatalf("oversized native selection: %d", resp.StatusCode)
	}
	fields := map[string]string{"csrf": s.csrf, "request_id": identity.Token(), "batch_id": identity.Token(), "title": "原题"}
	send := func(want int) map[string]any {
		t.Helper()
		status, body, _ := collaborativeUploadMultipart(t, s.client, endpoint, fields, "files", "a.png", tinyPNG)
		if status != want {
			t.Fatalf("file submission: status %d, want %d", status, want)
		}
		return body
	}
	send(200)
	send(200)
	fields["title"] = "不同标题"
	send(409)
	fields["request_id"] = identity.Token()
	if send(400)["field"] != "files" {
		t.Fatal("additional file exceeded quota without identifying the field")
	}
	assets, err := collaborative.ListAssets(context.Background(), s.app.db, collaborative.AssetFilter{CampaignID: camp.ID})
	if err != nil || len(assets) != 1 || assets[0].Title != "原题" {
		t.Fatal("an invalid selection or a retry persisted extra work")
	}
}

func TestCollaborativeUploadAutoDraftReplay(t *testing.T) {
	s := newTestSite(t)
	s.login(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	group, err := collaborative.GetGroupByNo(context.Background(), s.app.db, camp.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("/admin/collaborative/upload?campaign=%d&mode=group", camp.ID)
	form := url.Values{"group_id": {fmt.Sprint(group.ID)}, "body": {"研学记录"}, "auto_draft": {"1"}, "request_id": {identity.Token()}}
	submit := func() collaborative.Showcase {
		s.post(t, endpoint, form, 303)
		sh, err := collaborative.GetShowcaseByStation(context.Background(), s.app.db, camp.ID, group.StationID)
		if err != nil {
			t.Fatal(err)
		}
		return sh
	}
	before := submit()
	if after := submit(); len(collaborative.DecodeDraftItems(before.DraftItemsJSON)) != 1 || before != after {
		t.Fatal("replaying an accepted upload must not append twice or increment the draft version")
	}
}

func TestCollaborativeUploadBusyAndTextLimit(t *testing.T) {
	s := newStudentSubmissionSite(t)
	camp := collaborativeDefaultCampaign(t, s.app)
	student := collaborativeSeedRoster(t, s, camp.ID, 1)[0]
	endpoint := s.server.URL + "/m/" + student.Token + "/upload"
	values := url.Values{"csrf": {s.csrf}, "body": {strings.Repeat("研", camp.MaxTextChars)}, "request_id": {identity.Token()}}
	for len(s.app.uploadQueue) < cap(s.app.uploadQueue) {
		s.app.uploadQueue <- struct{}{}
	}
	resp, err := s.client.PostForm(endpoint, values)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatal("plain note form must respect server backpressure")
	}
	fields := map[string]string{"csrf": s.csrf, "request_id": values.Get("request_id"), "body": values.Get("body")}
	status, busy, _ := collaborativeUploadMultipart(t, s.client, endpoint, fields, "", "", nil)
	if status != 429 || busy["code"] != "busy" || busy["retryable"] != true || busy["retry_after"] == nil {
		t.Fatal("missing busy retry contract")
	}
	<-s.app.uploadQueue
	fields["body"] += "多"
	if status, result, _ := collaborativeUploadMultipart(t, s.client, endpoint, fields, "", "", nil); status != 400 || result["field"] != "body" {
		t.Fatal("text limit must identify the reflection field")
	}
	s.post(t, "/m/"+student.Token+"/upload", values, 303)
}
