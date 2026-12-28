package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const (
	CookieName = "mwatch_session"
	SessionTTL = 30 * 24 * time.Hour
)

var ErrInvalidSession = errors.New("invalid or expired session")

type Claims struct {
	UserID   int64  `json:"uid"`
	Username string `json:"usr"`
	Exp      int64  `json:"exp"`
}

type Manager struct {
	secret []byte
	secure bool
}

func NewManager(secret string, secure bool) *Manager {
	return &Manager{
		secret: []byte(secret),
		secure: secure,
	}
}

func (m *Manager) SetCookie(w http.ResponseWriter, userID int64, username string) error {
	claims := Claims{
		UserID:   userID,
		Username: username,
		Exp:      time.Now().Add(SessionTTL).Unix(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return fmt.Errorf("marshal session: %w", err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	sig := m.sign(encoded)
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    encoded + "." + sig,
		Path:     "/",
		MaxAge:   int(SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func (m *Manager) ClearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   m.secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (m *Manager) ParseRequest(r *http.Request) (Claims, error) {
	cookie, err := r.Cookie(CookieName)
	if err != nil {
		return Claims{}, ErrInvalidSession
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 2 {
		return Claims{}, ErrInvalidSession
	}
	expected := m.sign(parts[0])
	if !hmac.Equal([]byte(parts[1]), []byte(expected)) {
		return Claims{}, ErrInvalidSession
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, ErrInvalidSession
	}
	var claims Claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Claims{}, ErrInvalidSession
	}
	if time.Now().Unix() > claims.Exp {
		return Claims{}, ErrInvalidSession
	}
	return claims, nil
}

func (m *Manager) sign(encoded string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(encoded))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
