package main

import (
	"net/http"
	"time"
)

const workMediaTTL = 5 * time.Minute

func (a *App) redirectWorkMedia(w http.ResponseWriter, r *http.Request, scope string, id int64, file workFile, name, contentType string, download bool) {
	prefix, err := a.workPrefix(r.Context(), scope, id)
	if err != nil {
		w.Header().Set("Cache-Control", "private, no-store")
		a.logger.Error("media session lookup failed", "error", err)
		a.fail(w, r, http.StatusServiceUnavailable, "文件暂时不可用，请稍后再试")
		return
	}
	a.redirectSignedObject(w, r, prefix.key(file), name, contentType, download, workMediaTTL)
}

func (a *App) redirectSignedObject(w http.ResponseWriter, r *http.Request, key, name, contentType string, download bool, ttl time.Duration) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var location string
	var err error
	if r.Method == http.MethodHead {
		location, err = a.objects.signedHead(r.Context(), key, ttl)
	} else {
		location, err = a.objects.signedGet(r.Context(), key, name, contentType, download, ttl)
	}
	if err != nil {
		a.logger.Error("media signing failed", "method", r.Method)
		a.fail(w, r, http.StatusServiceUnavailable, "文件暂时不可用，请稍后再试")
		return
	}
	// Keep the method and Range request intact, without echoing the signed URL in HTML.
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusTemporaryRedirect)
}
