package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"pk95planboard/internal/api"
	"pk95planboard/internal/store"
)

const testToken = "test-token-0123456789-0123456789-abcdef"

// app builds the interface with a fresh store, as main.go does; sessions may be nil.
func app(t *testing.T, c Config) *Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if c.Sessions == nil {
		c.Sessions = NewSessions(nil)
	}
	if c.User == "" {
		c.User = "admin"
	}
	c.DataDir = t.TempDir()
	c.API = api.New(api.Deps{Token: testToken, Store: st, Session: c.Sessions})
	h, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// login posts the login form from the address peer, with X-Forwarded-For if xff is not empty.
func login(t *testing.T, h http.Handler, peer, xff, password string, remember bool) *httptest.ResponseRecorder {
	t.Helper()
	f := url.Values{"username": {"admin"}, "password": {password}, "csrf_token": {"form-token"}}
	if remember {
		f.Set("remember", "1")
	}
	r := httptest.NewRequest("POST", "/login", strings.NewReader(f.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(&http.Cookie{Name: loginCookie, Value: "form-token"})
	r.RemoteAddr = peer
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sessionOf(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return c
		}
	}
	t.Fatalf("no session cookie, status %d", w.Code)
	return nil
}

// board asks the API with the session cookie and returns the status.
func board(h http.Handler, c *http.Cookie) int {
	r := httptest.NewRequest("GET", "/api/board", nil)
	r.AddCookie(c)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

// restart is what a restart does: new sessions, loaded from the file of the data directory.
func restart(t *testing.T, file, password string) *Handler {
	t.Helper()
	s := NewSessions(nil)
	if err := s.Persist(file, LoginCheck("admin", password, "")); err != nil {
		t.Fatal(err)
	}
	return app(t, Config{Password: password, Sessions: s})
}

// "Angemeldet bleiben" survives a restart, but not a change of the password.
func TestRememberedSessionEndsWithPasswordChange(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ui-sessions.json")
	h := restart(t, file, "altes-passwort")
	cookie := sessionOf(t, login(t, h, "192.0.2.1:5000", "", "altes-passwort", true))

	if code := board(restart(t, file, "altes-passwort"), cookie); code != http.StatusOK {
		t.Fatalf("same password after a restart: %d, want 200", code)
	}
	if code := board(restart(t, file, "neues-passwort"), cookie); code != http.StatusUnauthorized {
		t.Fatalf("new password: the remembered session still works (%d)", code)
	}
	// gone for good, also when the old password comes back
	if code := board(restart(t, file, "altes-passwort"), cookie); code != http.StatusUnauthorized {
		t.Fatalf("old password again: %d, want 401", code)
	}
	b, _ := os.ReadFile(file)
	if strings.Contains(string(b), "altes-passwort") || strings.Contains(string(b), "neues-passwort") {
		t.Fatal("the session file contains the password")
	}
}

// A session file of an older version (a plain list, without the login check) is not trusted.
func TestOldSessionFileIsDropped(t *testing.T) {
	file := filepath.Join(t.TempDir(), "ui-sessions.json")
	old := `[{"key":"` + strings.Repeat("ab", 32) + `","user":"admin","csrf":"x","created":"2026-12-20T10:00:00Z"}]`
	if err := os.WriteFile(file, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSessions(nil)
	if err := s.Persist(file, LoginCheck("admin", "passwort", "")); err != nil {
		t.Fatal(err)
	}
	if n := len(s.sessions); n != 0 {
		t.Fatalf("%d sessions taken over from the old file", n)
	}
	var now map[string]any
	b, _ := os.ReadFile(file)
	if err := json.Unmarshal(b, &now); err != nil || now["check"] == "" {
		t.Fatalf("file not rewritten in the new form: %s", b)
	}
}

func TestLoginCheck(t *testing.T) {
	a := LoginCheck("admin", "passwort", "")
	for _, other := range []string{LoginCheck("admin", "anderes", ""), LoginCheck("chef", "passwort", ""), LoginCheck("admin", "", "$2a$10$x")} {
		if other == a {
			t.Fatal("different logins give the same check")
		}
	}
	if LoginCheck("admin", "passwort", "$2a$10$x") != LoginCheck("admin", "", "$2a$10$x") {
		t.Fatal("the hash wins over the password, as at the login")
	}
}

// TestClientAddr: X-Forwarded-For counts only from PK95_TRUSTED_PROXIES, read from the right.
func TestClientAddr(t *testing.T) {
	const list = "192.0.2.10, 198.51.100.0/24,::ffff:192.0.2.20, 2001:db8:1::/48, kein-proxy, 192.0.2.0/99,"
	if n := len(parseProxies(list)); n != 4 {
		t.Fatalf("%d proxies, the invalid entries are ignored", n)
	}
	for _, c := range []struct {
		name, proxies, peer string
		xff                 []string
		want                string
	}{
		{"no list: the header is ignored", "", "192.0.2.10:5000", []string{"203.0.113.7"}, "192.0.2.10"},
		{"loopback is not trusted by itself", "", "127.0.0.1:5000", []string{"203.0.113.7"}, "127.0.0.1"},
		{"only invalid entries", "kein-proxy", "192.0.2.10:5000", []string{"203.0.113.7"}, "192.0.2.10"},
		{"untrusted peer, forged header", list, "192.0.2.11:5000", []string{"203.0.113.7"}, "192.0.2.11"},
		{"trusted peer", list, "192.0.2.10:5000", []string{"203.0.113.7"}, "203.0.113.7"},
		{"forged left part", list, "192.0.2.10:5000", []string{"192.0.2.99, 203.0.113.7"}, "203.0.113.7"},
		{"forged with a proxy's address", list, "192.0.2.10:5000", []string{"192.0.2.10, 203.0.113.7"}, "203.0.113.7"},
		{"garbage on the left is not reached", list, "192.0.2.10:5000", []string{"quatsch, 203.0.113.7"}, "203.0.113.7"},
		{"two proxies", list, "192.0.2.10:5000", []string{"203.0.113.7, 198.51.100.4"}, "203.0.113.7"},
		{"two header lines", list, "192.0.2.10:5000", []string{"192.0.2.99", "203.0.113.7"}, "203.0.113.7"},
		{"no header", list, "192.0.2.10:5000", nil, "192.0.2.10"},
		{"empty header", list, "192.0.2.10:5000", []string{""}, "192.0.2.10"},
		{"invalid header", list, "192.0.2.10:5000", []string{"203.0.113.7, unknown"}, "192.0.2.10"},
		{"invalid behind a second proxy", list, "192.0.2.10:5000", []string{"unknown, 198.51.100.4"}, "192.0.2.10"},
		{"IPv4-mapped peer", list, "[::ffff:192.0.2.10]:5000", []string{"203.0.113.7"}, "203.0.113.7"},
		{"IPv4-mapped entry", list, "192.0.2.20:5000", []string{"::ffff:203.0.113.7"}, "203.0.113.7"},
		{"IPv6", list, "[2001:db8:1::5]:5000", []string{"2001:db8:2::7"}, "2001:db8:2::7"},
	} {
		h := &Handler{proxies: parseProxies(c.proxies)}
		r := httptest.NewRequest("POST", "/login", nil)
		r.RemoteAddr = c.peer
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		if got := h.clientAddr(r); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

// Behind a trusted proxy one visitor's wrong passwords do not lock out another one.
func TestLoginLockoutBehindProxy(t *testing.T) {
	for _, c := range []struct {
		proxies string
		other   int // the login of another visitor after the first one is locked out
	}{{"127.0.0.1", http.StatusSeeOther}, {"", http.StatusTooManyRequests}} {
		h := app(t, Config{Password: "richtig", TrustedProxies: c.proxies})
		for range loginFailures {
			login(t, h, "127.0.0.1:4000", "203.0.113.7", "falsch", false)
		}
		// a forged left part does not help the first visitor
		if code := login(t, h, "127.0.0.1:4000", "192.0.2.99, 203.0.113.7", "richtig", false).Code; code != http.StatusTooManyRequests {
			t.Errorf("proxies %q: the first visitor is not locked out: %d", c.proxies, code)
		}
		if code := login(t, h, "127.0.0.1:4000", "203.0.113.8", "richtig", false).Code; code != c.other {
			t.Errorf("proxies %q: the other visitor: %d, want %d", c.proxies, code, c.other)
		}
	}
}
