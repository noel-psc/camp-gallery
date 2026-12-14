package app

import (
	"net/http"
	"time"

	"sweet-camp/internal/storage"
)

const workMediaTTL = 5 * time.Minute

func (a *App) mediaPrefix(w http.ResponseWriter, r *http.Request, scope string, id int64) (workPrefix, bool) {
	prefix, err := a.workPrefix(r.Context(), scope, id)
	if err != nil {
		w.Header().Set("Cache-Control", "private, no-store")
		a.logger.Error("media session lookup failed", "error", err)
		a.fail(w, r, http.StatusServiceUnavailable, "文件暂时不可用，请稍后再试")
		return "", false
	}
	return prefix, true
}

func (a *App) redirectSignedObject(bucket *storage.Bucket, w http.ResponseWriter, r *http.Request, key, name string, download bool, ttl time.Duration) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var location string
	var err error
	if r.Method == http.MethodHead {
		location, err = bucket.SignedHead(r.Context(), key, ttl)
	} else {
		location, err = bucket.SignedGet(r.Context(), key, name, download, ttl)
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
