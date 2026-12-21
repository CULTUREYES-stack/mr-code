package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
)

const (
	// CookieName is the cookie that carries the paired phone's device token.
	CookieName = "nod_token"

	tokenBytes = 32
)

// GenerateToken returns a fresh 32-byte random device token as 64 hex characters.
func GenerateToken() (string, error) {
	buf := make([]byte, tokenBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HashToken returns the SHA-256 hash of a device token as hex. Only this hash
// is stored; the raw token is returned to the phone once, in its cookie.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// VerifyToken checks a token from a cookie against the stored hash using a
// constant-time comparison.
func (s *Store) VerifyToken(token string) bool {
	if token == "" {
		return false
	}
	h := HashToken(token)
	s.mu.Lock()
	stored := s.state.TokenHash
	s.mu.Unlock()
	if stored == "" || len(stored) != len(h) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(h), []byte(stored)) == 1
}

func setTokenCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   365 * 24 * 60 * 60,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearTokenCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
	})
}

func tokenFromRequest(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil {
		return ""
	}
	return c.Value
}
