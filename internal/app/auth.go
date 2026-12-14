package app

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/config"
	"sweet-camp/internal/identity"
)

type adminAccount struct {
	Username, DisplayName string
}

func (a *App) adminAccount() adminAccount { return a.administrator }

func configuredAdmin(db *sql.DB) (adminAccount, error) {
	admin := adminAccount{Username: strings.TrimSpace(config.Env("ADMIN_USERNAME", "admin"))}
	if len(admin.Username) > 48 || !teacherName.MatchString(admin.Username) {
		return admin, fmt.Errorf("ADMIN_USERNAME 只允许中英文、数字和 . _ @ -，最多 48 字节")
	}
	admin.DisplayName = strings.TrimSpace(config.Env("ADMIN_DISPLAY_NAME", admin.Username))
	if admin.DisplayName == "" || (admin.DisplayName != admin.Username && !validDisplayName(admin.DisplayName)) {
		return admin, fmt.Errorf("ADMIN_DISPLAY_NAME 需为 1 至 40 个字，不能包含换行或控制字符")
	}
	var taken bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM teachers WHERE username=?)", admin.Username).Scan(&taken); err != nil {
		return admin, err
	}
	if taken {
		return admin, fmt.Errorf("ADMIN_USERNAME 与已有教师账号冲突，请更换管理员账号")
	}
	return admin, nil
}

func (a *App) sign(kind, payload string) string {
	mac := hmac.New(sha256.New, []byte(a.cfg.SecretKey))
	mac.Write([]byte(kind + ":" + payload))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}
func (a *App) verify(kind, value string) (string, bool) {
	payload, signature, ok := strings.Cut(value, ".")
	if !ok {
		return "", false
	}
	expected := a.sign(kind, payload)
	_, wanted, _ := strings.Cut(expected, ".")
	return payload, hmac.Equal([]byte(signature), []byte(wanted))
}
func (a *App) cookie(w http.ResponseWriter, r *http.Request, name, value string, age int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: strings.HasPrefix(a.cfg.PublicBaseURL, "https://") || a.secureRequest(r), MaxAge: age})
}
func (a *App) isTrustedProxy(host string) bool {
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	for _, network := range a.cfg.TrustedProxies {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
func (a *App) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !a.isTrustedProxy(host) {
		return host
	}
	var forwarded []string
	for _, value := range r.Header.Values("X-Forwarded-For") {
		forwarded = append(forwarded, strings.Split(value, ",")...)
	}
	for i := len(forwarded) - 1; i >= 0; i-- {
		candidate := strings.TrimSpace(forwarded[i])
		if candidate == "" {
			continue
		}
		ip := net.ParseIP(candidate)
		if ip == nil {
			if host, _, splitErr := net.SplitHostPort(candidate); splitErr == nil {
				ip = net.ParseIP(host)
			}
		}
		if ip == nil || a.isTrustedProxy(ip.String()) {
			continue
		}
		return ip.String()
	}
	return host
}
func (a *App) secureRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if !a.isTrustedProxy(host) {
		return false
	}
	proto := r.Header.Get("X-Forwarded-Proto")
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}
func (a *App) csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie("camp_csrf"); err == nil {
		if payload, valid := a.verify("csrf", c.Value); valid {
			parts := strings.Split(payload, "_")
			if len(parts) == 2 {
				expires, _ := strconv.ParseInt(parts[1], 10, 64)
				if expires > a.now().Unix() {
					return parts[0]
				}
			}
		}
	}
	token := identity.Token()
	payload := token + "_" + strconv.FormatInt(a.now().Add(24*time.Hour).Unix(), 10)
	a.cookie(w, r, "camp_csrf", a.sign("csrf", payload), 24*3600)
	return token
}
func (a *App) validCSRF(r *http.Request, token string) bool {
	c, err := r.Cookie("camp_csrf")
	if err != nil {
		return false
	}
	payload, valid := a.verify("csrf", c.Value)
	if !valid {
		return false
	}
	parts := strings.Split(payload, "_")
	if len(parts) != 2 {
		return false
	}
	expires, _ := strconv.ParseInt(parts[1], 10, 64)
	if expires <= a.now().Unix() || len(token) == 0 || subtle.ConstantTimeCompare([]byte(token), []byte(parts[0])) != 1 {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	return true
}
func (a *App) adminSessionKey() string {
	return "admin:" + a.administrator.Username + ":" + a.cfg.AdminPassword
}

func (a *App) isAdmin(r *http.Request) bool {
	c, err := r.Cookie("camp_admin")
	if err != nil {
		return false
	}
	payload, valid := a.verify(a.adminSessionKey(), c.Value)
	if !valid {
		return false
	}
	deadline, _, _ := strings.Cut(payload, "_")
	expires, _ := strconv.ParseInt(deadline, 10, 64)
	return expires > a.now().Unix()
}

const (
	loginMaxFailures = 20
	loginLockWindow  = 5 * time.Minute
)

func safeAdminNext(raw string) string {
	if raw == "" {
		return "/admin/workbench"
	}
	if strings.HasPrefix(raw, "/admin") && !strings.HasPrefix(raw, "//") && !strings.ContainsAny(raw, "\r\n\\") {
		return raw
	}
	return "/admin"
}

func (a *App) adminOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		staff, err := a.currentTeacher(r)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if staff != nil {
			r = access.WithStaff(r, staff)
		} else if !a.isAdmin(r) {
			if wantsJSON(r) {
				a.fail(w, r, 401, "登录已失效，请重新登录")
			} else if strings.HasPrefix(r.URL.Path, "/admin/collaborative") || (r.Method == http.MethodGet && r.PathValue("token") == "") {
				http.Redirect(w, r, "/admin/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			} else {
				http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			}
			return
		}
		next(w, r)
	}
}
func (a *App) parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(30 * time.Second))
	if err := r.ParseForm(); err != nil {
		a.fail(w, r, 400, "表单内容过大或格式不正确")
		return false
	}
	if !a.validCSRF(r, r.FormValue("csrf")) {
		a.fail(w, r, 403, "页面已过期，请刷新后重试")
		return false
	}
	return true
}
func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		next := safeAdminNext(r.URL.Query().Get("next"))
		staff, err := a.currentTeacher(r)
		if err != nil {
			a.internal(w, r, err)
			return
		}
		if staff != nil || a.isAdmin(r) {
			http.Redirect(w, r, next, 303)
			return
		}
		if wantsJSON(r) {
			writeJSON(w, http.StatusOK, map[string]string{"csrf": a.csrfToken(w, r)})
			return
		}
		a.render(w, r, "login", Page{Title: "教师登录", Next: next}, 200)
		return
	}
	if !a.parseForm(w, r) {
		return
	}
	rawNext := r.FormValue("next")
	if rawNext == "" {
		rawNext = r.URL.Query().Get("next")
	}
	next := safeAdminNext(rawNext)
	ip := a.clientIP(r)
	a.loginMu.Lock()
	attempt := a.attempts[ip]
	now := a.now()
	if attempt.Until.Before(now) {
		attempt = loginAttempt{Until: now.Add(loginLockWindow)}
	}
	if attempt.Failures >= loginMaxFailures {
		a.loginMu.Unlock()
		w.Header().Set("Retry-After", "300")
		a.render(w, r, "login", Page{Error: "尝试次数较多，请 5 分钟后再试", Next: next}, 429)
		return
	}
	username, password := strings.TrimSpace(r.PostForm.Get("username")), r.PostForm.Get("password")
	var session string
	if strings.EqualFold(username, a.administrator.Username) {
		expected, provided := sha256.Sum256([]byte(a.cfg.AdminPassword)), sha256.Sum256([]byte(password))
		if subtle.ConstantTimeCompare(expected[:], provided[:]) == 1 {
			payload := fmt.Sprintf("%d_%s", now.Add(12*time.Hour).Unix(), identity.Token())
			session = a.sign(a.adminSessionKey(), payload)
		}
	} else if username != "" {
		var err error
		session, err = a.teacherLogin(r.Context(), username, password)
		if err != nil {
			a.loginMu.Unlock()
			a.internal(w, r, err)
			return
		}
	}
	if session == "" {
		attempt.Failures++
		if len(a.attempts) >= 1024 {
			for key, v := range a.attempts {
				if v.Until.Before(now) {
					delete(a.attempts, key)
				}
			}
		}
		if _, exists := a.attempts[ip]; !exists && len(a.attempts) >= 1024 {
			oldestKey, oldest := "", time.Time{}
			for key, v := range a.attempts {
				if oldestKey == "" || v.Until.Before(oldest) {
					oldestKey, oldest = key, v.Until
				}
			}
			delete(a.attempts, oldestKey)
		}
		a.attempts[ip] = attempt
		a.loginMu.Unlock()
		a.render(w, r, "login", Page{Error: "账号或密码不正确，请检查后重试", Next: next}, 401)
		return
	}
	delete(a.attempts, ip)
	a.loginMu.Unlock()
	a.live.endSession(r)
	a.cookie(w, r, "camp_admin", session, 12*3600)
	http.Redirect(w, r, next, 303)
}
func (a *App) logout(w http.ResponseWriter, r *http.Request) {
	if !a.parseForm(w, r) {
		return
	}
	a.live.endSession(r)
	a.cookie(w, r, "camp_admin", "", -1)
	http.Redirect(w, r, "/admin/login", 303)
}
