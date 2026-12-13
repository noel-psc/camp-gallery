package main

import (
	"net/http"
	"strconv"
)

func writeAPIError(w http.ResponseWriter, status int, msg, field string) {
	code := "invalid_request"
	retry := false
	switch status {
	case 401:
		code = "unauthorized"
	case 403:
		code = "forbidden"
	case 404:
		code = "not_found"
	case 408:
		code, retry = "timeout", true
	case 409:
		code = "conflict"
	case 413:
		code = "too_large"
	case 429:
		code, retry = "busy", true
	case 507:
		code = "storage_full"
	default:
		if status >= 500 {
			code, retry = "internal", true
		}
	}
	body := map[string]any{"ok": false, "error": msg, "code": code, "retryable": retry}
	if field != "" {
		body["field"] = field
	}
	if seconds, err := strconv.Atoi(w.Header().Get("Retry-After")); err == nil && seconds > 0 {
		body["retry_after"] = seconds
	}
	writeJSON(w, status, body)
}
