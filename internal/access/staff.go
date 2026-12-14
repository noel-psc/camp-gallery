package access

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"sweet-camp/internal/identity"
)

type staffKey struct{}
type Scope struct {
	Kind string
	ID   int64
}
type Identity struct {
	ID          int64
	Username    string
	DisplayName string
	Roles       map[Scope]string
}

func WithStaff(r *http.Request, staff *Identity) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), staffKey{}, staff))
}
func From(ctx context.Context) *Identity {
	s, _ := ctx.Value(staffKey{}).(*Identity)
	return s
}

// Only call from authenticated admin handlers. The environment administrator has no teacher record.
func Role(ctx context.Context, kind string, id int64) string {
	if s := From(ctx); s != nil {
		return s.Roles[Scope{kind, id}]
	}
	return "admin"
}
func CanManage(ctx context.Context, kind string, id int64) bool {
	role := Role(ctx, kind, id)
	return role == "admin" || role == "owner"
}

func TeacherDigest(password, salt string) (string, error) {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), 600000, 32)
	if err != nil {
		return "", err
	}
	return "pbkdf2-sha256-600000:" + salt + ":" + hex.EncodeToString(key), nil
}
func HashTeacherPassword(password string) (string, error) {
	if len(password) < 12 || len(password) > 128 || strings.TrimSpace(password) == "" {
		return "", errors.New("密码长度须为 12 至 128 字节，不能全为空白")
	}
	return TeacherDigest(password, identity.Token())
}

func (s *Identity) ManagesActivities() bool {
	if s == nil {
		return true
	}
	for _, role := range s.Roles {
		if role == "owner" {
			return true
		}
	}
	return false
}
