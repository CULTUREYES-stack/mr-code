package tools

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A page that sends the reader to another port leads to another program,
// which needs a yes of its own.
func TestAnotherPortIsAnotherSite(t *testing.T) {
	old := webTransport
	webTransport = http.DefaultTransport
	defer func() { webTransport = old }()
	inner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("inner page")) }))
	defer inner.Close()
	outer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, inner.URL, http.StatusFound) }))
	defer outer.Close()
	p := gitProject(t, map[string]string{"a.txt": "a\n"})
	if got := use(t, p, "web_fetch", map[string]any{"url": outer.URL}); strings.Contains(got, "inner page") || !strings.Contains(got, "moved to another site") {
		t.Errorf("followed: %q", got)
	}
}
