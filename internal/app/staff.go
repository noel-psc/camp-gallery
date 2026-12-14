package app

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"sweet-camp/internal/access"
	"sweet-camp/internal/identity"
)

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
		salt = identity.Token()
	}
	candidate, err := access.TeacherDigest(password, salt)
	if err != nil || !hmac.Equal([]byte(stored), []byte(candidate)) {
		return "", err
	}
	return a.sign("teacher", fmt.Sprintf("%d|%d|%d|%s", id, revision, a.now().Add(12*time.Hour).Unix(), identity.Token())), nil
}
func (a *App) currentTeacher(r *http.Request) (*access.Identity, error) {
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
	rows, err := a.db.QueryContext(r.Context(), `SELECT t.username,coalesce(nullif(t.display_name,''),t.username),coalesce(r.kind,''),coalesce(r.activity_id,0),coalesce(r.role,'')
 FROM teachers t LEFT JOIN teacher_roles r ON t.id=r.teacher_id
 WHERE t.id=? AND t.revision=? AND t.enabled=1`, id, revision)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var s *access.Identity
	for rows.Next() {
		if s == nil {
			s = &access.Identity{ID: id, Roles: make(map[access.Scope]string)}
		}
		var scope access.Scope
		var role string
		if err := rows.Scan(&s.Username, &s.DisplayName, &scope.Kind, &scope.ID, &role); err != nil {
			return nil, err
		}
		if role != "" {
			s.Roles[scope] = role
		}
	}
	return s, rows.Err()
}
