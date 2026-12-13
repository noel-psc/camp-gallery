package main

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestUploadErrorContract(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		retry  bool
	}{
		{400, "invalid_request", false}, {403, "forbidden", false}, {404, "not_found", false},
		{408, "timeout", true}, {409, "conflict", false}, {413, "too_large", false},
		{429, "busy", true}, {500, "internal", true}, {507, "storage_full", false},
	} {
		w := httptest.NewRecorder()
		if tc.status == 429 {
			w.Header().Set("Retry-After", "5")
		}
		writeAPIError(w, tc.status, "请核对", "files")
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != tc.status || body["ok"] != false || body["retryable"] != tc.retry || body["code"] != tc.code || body["error"] != "请核对" || body["field"] != "files" {
			t.Fatal(tc, body, err)
		}
		if tc.status == 429 && body["retry_after"] != float64(5) {
			t.Fatal("retry interval missing", body)
		}
	}
}
