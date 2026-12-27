package daemon

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"

	webui "github.com/CULTUREYES-stack/mr-code/internal/nod/web"
	"github.com/coder/websocket"
)

// maxJSONBody bounds request bodies on the small JSON API endpoints.
const maxJSONBody = 64 * 1024

// maxImageBody bounds a message carrying a picture from the phone; the page
// makes the picture smaller before it sends it.
const maxImageBody = 6 << 20

// Handler returns the daemon's single HTTP mux:
//
//	public (no cookie):   /, /app.js, /app.css, /manifest.webmanifest,
//	                      /icons/*, /fonts/*, /sw.js, /static/*, /api/pair
//	protected (cookie):   /api/session, /api/message, /api/answer,
//	                      /api/unlink, /ws, and anything else
//
// Every protected route answers 401 {"error":"unauthorized"} without a valid
// nod_token cookie; localhost is not the security boundary once Funnel
// publishes the port.
func (d *Daemon) Handler(fsys fs.FS) http.Handler {
	if fsys == nil {
		fsys = webui.FS()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch path {
		case "/api/pair":
			d.handlePair(w, r)
			return
		case "/api/session":
			if !d.requireAuth(w, r) {
				return
			}
			d.handleSession(w, r)
			return
		case "/api/message":
			if !d.requireAuth(w, r) {
				return
			}
			d.handleMessage(w, r)
			return
		case "/api/answer":
			if !d.requireAuth(w, r) {
				return
			}
			d.handleAnswer(w, r)
			return
		case "/api/unlink":
			if !d.requireAuth(w, r) {
				return
			}
			d.handleUnlink(w, r)
			return
		case "/ws":
			if !d.requireAuth(w, r) {
				return
			}
			d.handleWS(w, r)
			return
		}

		if isPublicStaticPath(path) {
			d.serveStatic(w, r, fsys, strings.TrimPrefix(path, "/"))
			return
		}
		if !d.requireAuth(w, r) {
			return
		}
		http.NotFound(w, r)
	})
}

// isPublicStaticPath lists what anyone may fetch without a cookie; none of it
// carries session data.
func isPublicStaticPath(path string) bool {
	switch path {
	case "/", "/index.html", "/app.js", "/app.css", "/manifest.webmanifest", "/sw.js":
		return true
	}
	return strings.HasPrefix(path, "/icons/") ||
		strings.HasPrefix(path, "/fonts/") ||
		strings.HasPrefix(path, "/static/")
}

// staticContentType names the content type of the embedded app files
// explicitly, so the phone gets the right type whatever the computer's
// mime.types says (a .webmanifest in particular is often reported as plain
// text or nothing at all).
func staticContentType(name string) string {
	switch {
	case strings.HasSuffix(name, ".html"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(name, ".js"):
		return "text/javascript; charset=utf-8"
	case strings.HasSuffix(name, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".webmanifest"):
		return "application/manifest+json; charset=utf-8"
	case strings.HasSuffix(name, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(name, ".png"):
		return "image/png"
	case strings.HasSuffix(name, ".woff2"):
		return "font/woff2"
	case strings.HasSuffix(name, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(name, ".ico"):
		return "image/x-icon"
	}
	return ""
}

func (d *Daemon) serveStatic(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string) {
	if name == "" {
		name = "index.html"
	}
	f, err := fsys.Open(name)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrInvalid) {
			http.NotFound(w, r)
			return
		}
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		http.NotFound(w, r)
		return
	}
	rs, ok := f.(io.ReadSeeker)
	if !ok {
		data, err := io.ReadAll(f)
		if err != nil {
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		rs = bytes.NewReader(data)
	}
	if ct := staticContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	// The shell and its assets change when a new nod is installed: let the
	// phone revalidate (ETag/Last-Modified come from ServeContent) instead of
	// caching blindly. The manifest and shell carry no session data. The
	// self-hosted fonts never change under their name, so they get a long
	// immutable cache.
	cache := "no-cache"
	if strings.HasPrefix(name, "fonts/") {
		cache = "public, max-age=31536000, immutable"
	}
	w.Header().Set("Cache-Control", cache)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), rs)
}

// requireAuth enforces the nod_token cookie. It writes 401 JSON and returns
// false when the cookie is missing, wrong, or the phone is unlinked.
func (d *Daemon) requireAuth(w http.ResponseWriter, r *http.Request) bool {
	if !d.store.VerifyToken(tokenFromRequest(r)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// sender is the address a request comes from. Tailscale brings every phone in
// from this computer and names the real one, last, in X-Forwarded-For.
func sender(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		names := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if last := strings.TrimSpace(names[len(names)-1]); last != "" {
			return last
		}
	}
	return host
}

type pairRequest struct {
	Code string `json:"code"`
}

func (d *Daemon) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	var req pairRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if err := d.pairs.Check(req.Code, sender(r)); err != nil {
		status := http.StatusBadRequest
		code := err.Error()
		switch {
		case errors.Is(err, ErrCodeExpired):
			status = http.StatusGone
			code = "expired"
		case errors.Is(err, ErrRateLimited):
			status = http.StatusTooManyRequests
			code = "rate_limited"
		case errors.Is(err, ErrWrongCode):
			status = http.StatusBadRequest
			code = "wrong"
		}
		writeJSON(w, status, map[string]string{"error": code})
		return
	}
	token, err := GenerateToken()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	if err := d.store.AddDevice(HashToken(token), deviceLabel(r), d.now()); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	setTokenCookie(w, token)
	d.hub.notify()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func deviceLabel(r *http.Request) string {
	ua := r.UserAgent()
	if ua == "" {
		return "phone"
	}
	if len(ua) > 120 {
		ua = ua[:120]
	}
	return ua
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return decodeJSONUpTo(w, r, v, maxJSONBody)
}

func decodeJSONUpTo(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return errors.New("empty body")
	}
	return json.Unmarshal(data, v)
}

func (d *Daemon) handleSession(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	// Browsers drop a cookie after a year at most: each visit starts it again.
	setTokenCookie(w, tokenFromRequest(r))
	writeJSON(w, http.StatusOK, d.SnapshotFor(r.URL.Query().Get("s")))
}

// Every message and answer names the session it is for; one without a
// session is refused rather than sent to some window.
type messageRequest struct {
	Session string `json:"session"`
	Text    string `json:"text"`
	// Image is a picture from the phone, base64, and Name its file name.
	Image string `json:"image,omitempty"`
	Name  string `json:"name,omitempty"`
}

func (d *Daemon) handleMessage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	var req messageRequest
	if err := decodeJSONUpTo(w, r, &req, maxImageBody); err != nil || (strings.TrimSpace(req.Text) == "" && req.Image == "") || req.Session == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if req.Image != "" {
		if _, err := base64.StdEncoding.DecodeString(req.Image); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
			return
		}
	}
	if err := d.SendMessage(req.Session, req.Text, req.Image, req.Name); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "link_down"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type answerRequest struct {
	Session string `json:"session"`
	ID      string `json:"id"`
	Value   string `json:"value"`
	// Text is what the owner wrote with the answer, if anything.
	Text string `json:"text"`
}

func (d *Daemon) handleAnswer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	var req answerRequest
	if err := decodeJSON(w, r, &req); err != nil || req.ID == "" || req.Value == "" || req.Session == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad_request"})
		return
	}
	if err := d.SubmitAnswer(req.Session, req.ID, req.Value, req.Text); err != nil {
		switch {
		case errors.Is(err, AnswerAlreadyAnswered):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "already_answered"})
		case errors.Is(err, AnswerNoBridge):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "link_down"})
		default:
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (d *Daemon) handleUnlink(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	// The phone's own unlink forgets that phone only.
	if err := d.forgetDevice(tokenFromRequest(r)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	clearTokenCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (d *Daemon) handleWS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method_not_allowed"})
		return
	}
	// Same-origin only (the default): the phone page is served by this same
	// daemon, including through Tailscale Funnel where Origin and Host both
	// carry the https://<machine>.<tailnet>.ts.net name.
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	c.SetReadLimit(1024)
	sel := r.URL.Query().Get("s")
	d.hub.serve(c, HashToken(tokenFromRequest(r)), func() Snapshot { return d.SnapshotFor(sel) })
}
