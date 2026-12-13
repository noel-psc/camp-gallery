package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type staffKey struct{}
type activityScope struct {
	kind string
	id   int64
}
type staffIdentity struct {
	ID       int64
	Username string
	roles    map[activityScope]string
}

func withStaff(r *http.Request, staff *staffIdentity) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), staffKey{}, staff))
}
func staffFrom(ctx context.Context) *staffIdentity {
	s, _ := ctx.Value(staffKey{}).(*staffIdentity)
	return s
}

// Only call from authenticated admin handlers. The environment administrator has no teacher record.
func staffRole(ctx context.Context, kind string, id int64) string {
	if s := staffFrom(ctx); s != nil {
		return s.roles[activityScope{kind, id}]
	}
	return "admin"
}
func staffCanManage(ctx context.Context, kind string, id int64) bool {
	role := staffRole(ctx, kind, id)
	return role == "admin" || role == "owner"
}

func teacherDigest(password, salt string) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), 600000, 32)
	if err != nil {
		return "", err
	}
	return "pbkdf2-sha256-600000:" + salt + ":" + hex.EncodeToString(key), nil
}
func hashTeacherPassword(password string) (string, error) {
	if len(password) < 12 || len(password) > 128 || strings.TrimSpace(password) == "" {
		return "", errors.New("密码长度须为 12 至 128 字节，不能全为空白")
	}
	return teacherDigest(password, randomID())
}
func (a *App) teacherLogin(ctx context.Context, username, password string) (string, error) {
	if len(username) > 48 || len(password) > 128 {
		return "", nil
	}
	var id, revision int64
	var stored string
	err := a.db.QueryRowContext(ctx, "SELECT id,revision,password_hash FROM teachers WHERE username=? AND enabled=1", username).Scan(&id, &revision, &stored)
	if err != nil && err != sql.ErrNoRows {
		return "", err
	}
	// Do the same derivation when a name is unknown or disabled.
	_, rest, _ := strings.Cut(stored, ":")
	salt, _, _ := strings.Cut(rest, ":")
	if salt == "" {
		salt = randomID()
	}
	candidate, err := teacherDigest(password, salt)
	if err != nil || !hmac.Equal([]byte(stored), []byte(candidate)) {
		return "", err
	}
	return a.sign("teacher", fmt.Sprintf("%d|%d|%d|%s", id, revision, a.now().Add(12*time.Hour).Unix(), randomID())), nil
}
func (a *App) currentTeacher(r *http.Request) (*staffIdentity, error) {
	c, err := r.Cookie("camp_admin")
	if err != nil || !strings.Contains(c.Value, "|") {
		return nil, nil
	}
	payload, valid := a.verify("teacher", c.Value)
	if !valid {
		return nil, nil
	}
	var id, revision, expires int64
	if _, err := fmt.Sscanf(payload, "%d|%d|%d|", &id, &revision, &expires); err != nil || expires <= a.now().Unix() {
		return nil, nil
	}
	rows, err := a.db.QueryContext(r.Context(), `SELECT t.username,coalesce(r.kind,''),coalesce(r.activity_id,0),coalesce(r.role,'')
 FROM teachers t LEFT JOIN teacher_roles r ON t.id=r.teacher_id
 WHERE t.id=? AND t.revision=? AND t.enabled=1`, id, revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var s *staffIdentity
	for rows.Next() {
		if s == nil {
			s = &staffIdentity{ID: id, roles: make(map[activityScope]string)}
		}
		var scope activityScope
		var role string
		if err := rows.Scan(&s.Username, &scope.kind, &scope.id, &role); err != nil {
			return nil, err
		}
		if role != "" {
			s.roles[scope] = role
		}
	}
	return s, rows.Err()
}

func (s *staffIdentity) ManagesActivities() bool {
	if s == nil {
		return true
	}
	for _, role := range s.roles {
		if role == "owner" {
			return true
		}
	}
	return false
}
