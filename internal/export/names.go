package export

import (
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sweet-camp/internal/session"
	"sweet-camp/internal/textutil"
)

func Component(value string) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\<>:"|?*`, r) {
			return '_'
		}
		return r
	}, value)
	value = strings.Trim(value, " .")
	value = textutil.Truncate(value, 100)
	for len(value) > 200 {
		_, size := utf8.DecodeLastRuneInString(value)
		value = value[:len(value)-size]
	}
	if value == "" {
		return "未命名"
	}
	return value
}
func Cell(value string) string {
	trimmed := strings.TrimLeftFunc(value, unicode.IsSpace)
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func Filename(scope, title string, created time.Time) string {
	suffix := "_作品_"
	if scope == "collaborative" {
		suffix = "_全部成果_"
	}
	return Component(title) + suffix + created.In(session.Shanghai).Format("20060102_150405") + ".zip"
}

func SetHeaders(w http.ResponseWriter, scope, title string, created time.Time) {
	name := Filename(scope, title, created)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
}
