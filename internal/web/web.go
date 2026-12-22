// Package web is the web interface of PK95 PlanBoard in the PK95 design (ui-kit of PK95 Core,
// copied to ui/). It runs with a password (PK95_UI_PASSWORD or PK95_UI_PASSWORD_HASH) or in demo
// mode: login, session and CSRF here; the pages get their first data from the app's own API
// (called in-process with the session) and their actions call the API from the browser with the
// session cookie and the CSRF header. The API token never reaches the browser.
package web

import (
	"bytes"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"golang.org/x/crypto/bcrypt"
)

//go:embed ui static templates
var files embed.FS

// Config of the interface.
type Config struct {
	Version      string
	User         string // default admin
	Password     string // PK95_UI_PASSWORD
	PasswordHash string // PK95_UI_PASSWORD_HASH (bcrypt), wins over Password
	URL          string // PK95_UI_URL, the interface's HTTPS address; without it no passkeys
	DataDir      string // where the passkeys are kept
	Demo         bool   // PK95_DEMO: banner, login hint, passkeys locked
	// TrustedProxies is PK95_TRUSTED_PROXIES: IPs or CIDRs whose X-Forwarded-For names the
	// visitor for the login limit; empty: the header is ignored.
	TrustedProxies string
	API            http.Handler
	Sessions       *Sessions
	Now            func() time.Time
}

// Handler serves the interface and passes everything else to the API.
type Handler struct {
	c       Config
	proxies []netip.Prefix // see clientAddr
	hash    []byte
	pages   map[string]*template.Template
	login   *template.Template
	assets  http.Handler
	static  http.Handler

	wa   *webauthn.WebAuthn // nil: passkeys are off
	keys *passkeyStore
}

type navItem struct{ Key, Path, Label, Icon string }

// The menu: the same pages as api.Menu.
var nav = []navItem{
	{"board", "/", "Board", "board"},
	{"products", "/products", "Produkte", "box"},
	{"settings", "/settings", "Einstellungen", "cog"},
}

// The product colours (api.Colors) and their names for the picker.
var (
	colorOrder  = []string{"cerulean", "violet", "emerald", "amber", "rose", "green", "red", "gray"}
	colorLabels = map[string]string{"cerulean": "Blau", "violet": "Violett", "emerald": "Smaragd", "amber": "Bernstein",
		"rose": "Rosa", "green": "Grün", "red": "Rot", "gray": "Grau"}
)

// Icons the kit does not have (Heroicons outline, 24 px).
var extraIcons = map[string]string{
	"board":        "M9 4.5v15m6-15v15m-10.875 0h15.75c.621 0 1.125-.504 1.125-1.125V5.625c0-.621-.504-1.125-1.125-1.125H4.125C3.504 4.5 3 5.004 3 5.625v12.75c0 .621.504 1.125 1.125 1.125z",
	"calendar":     "M6.75 3v2.25M17.25 3v2.25M3 18.75V7.5a2.25 2.25 0 012.25-2.25h13.5A2.25 2.25 0 0121 7.5v11.25m-18 0A2.25 2.25 0 005.25 21h13.5A2.25 2.25 0 0021 18.75m-18 0v-7.5A2.25 2.25 0 015.25 9h13.5A2.25 2.25 0 0121 11.25v7.5",
	"tag":          "M9.568 3H5.25A2.25 2.25 0 003 5.25v4.318c0 .597.237 1.17.659 1.591l9.581 9.581c.699.699 1.78.872 2.607.33a18.095 18.095 0 005.223-5.223c.542-.827.369-1.908-.33-2.607L11.16 3.66A2.25 2.25 0 009.568 3z M6 6h.008v.008H6V6z",
	"bug":          "M12 12.75c1.148 0 2.278.08 3.383.237 1.037.146 1.866.966 1.866 2.013 0 3.728-2.35 6.75-5.25 6.75S6.75 18.728 6.75 15c0-1.046.83-1.867 1.866-2.013A24.204 24.204 0 0112 12.75zm0 0c2.883 0 5.647.508 8.207 1.44a23.91 23.91 0 01-1.152 6.06M12 12.75c-2.883 0-5.647.508-8.208 1.44.125 2.104.52 4.136 1.153 6.06M12 12.75a2.25 2.25 0 002.248-2.354M12 12.75a2.25 2.25 0 01-2.248-2.354M12 8.25c.995 0 1.971-.08 2.922-.236.403-.066.74-.358.795-.762a3.778 3.778 0 00-.399-2.25M12 8.25c-.995 0-1.97-.08-2.922-.236-.402-.066-.74-.358-.795-.762a3.734 3.734 0 01.4-2.253M12 8.25a2.25 2.25 0 00-2.248 2.146M12 8.25a2.25 2.25 0 012.248 2.146M8.683 5a6.032 6.032 0 01-1.155-1.002c.07-.63.27-1.222.574-1.747m.581 2.749A3.75 3.75 0 0115.318 5m0 0c.427-.283.815-.62 1.155-.999a4.471 4.471 0 00-.575-1.752M4.921 6a24.048 24.048 0 00-.392 3.314c1.668.546 3.416.914 5.223 1.082M19.08 6c.205 1.08.337 2.187.392 3.314a23.882 23.882 0 01-5.223 1.082",
	"trending":     "M2.25 18L9 11.25l4.306 4.307a11.95 11.95 0 015.814-5.519l2.74-1.22m0 0l-5.94-2.28m5.94 2.28l-2.28 5.941",
	"check-circle": "M9 12.75L11.25 15 15 9.75M21 12a9 9 0 11-18 0 9 9 0 0118 0z",
	"archive":      "M20.25 7.5l-.625 10.632a2.25 2.25 0 01-2.247 2.118H6.622a2.25 2.25 0 01-2.247-2.118L3.75 7.5m6 4.125l2.25 2.25m0 0l2.25 2.25M12 13.875l2.25-2.25M12 13.875l-2.25 2.25M3.375 7.5h17.25c.621 0 1.125-.504 1.125-1.125v-1.5c0-.621-.504-1.125-1.125-1.125H3.375c-.621 0-1.125.504-1.125 1.125v1.5c0 .621.504 1.125 1.125 1.125z",
	"arrow-up":     "M4.5 10.5L12 3m0 0l7.5 7.5M12 3v18",
	"arrow-down":   "M19.5 13.5L12 21m0 0l-7.5-7.5M12 21V3",
	"arrow-left":   "M10.5 19.5L3 12m0 0l7.5-7.5M3 12h18",
	"chat":         "M7.5 8.25h9m-9 3H12m-9.75 1.51c0 1.6 1.123 2.994 2.707 3.227 1.129.166 2.27.293 3.423.379.35.026.67.21.865.501L12 21l2.755-4.133a1.14 1.14 0 01.865-.501 48.172 48.172 0 003.423-.379c1.584-.233 2.707-1.626 2.707-3.228V6.741c0-1.602-1.123-2.995-2.707-3.228A48.394 48.394 0 0012 3c-2.392 0-4.744.175-7.043.513C3.373 3.746 2.25 5.14 2.25 6.741v6.018z",
	"funnel":       "M12 3c2.755 0 5.455.232 8.083.678.533.09.917.556.917 1.096v1.044a2.25 2.25 0 01-.659 1.591l-5.432 5.432a2.25 2.25 0 00-.659 1.591v2.927a2.25 2.25 0 01-1.244 2.013L9.75 21v-6.568a2.25 2.25 0 00-.659-1.591L3.659 7.409A2.25 2.25 0 013 5.818V4.774c0-.54.384-1.006.917-1.096A48.32 48.32 0 0112 3z",
}

// New checks the configuration and parses the templates.
func New(c Config) (*Handler, error) {
	if c.Password == "" && c.PasswordHash == "" {
		return nil, errors.New("web: no password")
	}
	if c.User == "" {
		c.User = "admin"
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Sessions == nil {
		c.Sessions = NewSessions(c.Now)
	}
	h := &Handler{c: c, pages: map[string]*template.Template{}, proxies: parseProxies(c.TrustedProxies)}
	if c.PasswordHash != "" {
		if _, err := bcrypt.Cost([]byte(c.PasswordHash)); err != nil {
			return nil, fmt.Errorf("PK95_UI_PASSWORD_HASH is not a bcrypt hash: %w", err)
		}
		h.hash = []byte(c.PasswordHash)
		if c.Password != "" {
			slog.Warn("PK95_UI_PASSWORD_HASH and PK95_UI_PASSWORD are both set: the hash counts")
		}
	}
	icons := map[string]string{}
	b, err := files.ReadFile("ui/icons.json")
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &icons); err != nil {
		return nil, err
	}
	for k, v := range extraIcons {
		icons[k] = v
	}
	funcs := h.funcs(icons)
	base, err := template.New("").Funcs(funcs).ParseFS(files, "templates/layout.html", "templates/partials.html")
	if err != nil {
		return nil, err
	}
	for _, key := range []string{"board", "products", "settings", "update", "account"} {
		t, err := template.Must(base.Clone()).ParseFS(files, "templates/"+key+".html")
		if err != nil {
			return nil, err
		}
		h.pages[key] = t
	}
	if err := h.setupPasskeys(); err != nil {
		return nil, err
	}
	if h.login, err = template.New("").Funcs(funcs).ParseFS(files, "templates/login.html"); err != nil {
		return nil, err
	}
	ui, _ := fs.Sub(files, "ui")
	st, _ := fs.Sub(files, "static")
	h.assets = http.StripPrefix("/ui/", http.FileServerFS(ui))
	h.static = http.StripPrefix("/static/", http.FileServerFS(st))
	return h, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	get := r.Method == http.MethodGet || r.Method == http.MethodHead
	switch {
	case strings.HasPrefix(p, "/ui/") || strings.HasPrefix(p, "/static/"):
		if strings.HasSuffix(p, "/") || !get {
			http.NotFound(w, r)
			return
		}
		// the links carry ?v=<version>
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(p, "/ui/") {
			h.assets.ServeHTTP(w, r)
		} else {
			h.static.ServeHTTP(w, r)
		}
	case p == "/login" && r.Method == http.MethodPost:
		h.handleLogin(w, r)
	case p == "/login" && get:
		if h.c.Sessions.lookup(r) != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		h.renderLogin(w, r, http.StatusOK, "", "", false)
	case p == "/login/passkey/options" && r.Method == http.MethodGet:
		h.passkeyLoginOptions(w, r)
	case p == "/login/passkey" && r.Method == http.MethodPost:
		h.passkeyLogin(w, r)
	case p == "/logout" && r.Method == http.MethodPost:
		h.handleLogout(w, r)
	case p == "/account" && get:
		h.servePage(w, r, "account", "Passkeys", nil)
	case strings.HasPrefix(p, "/account/"):
		if h.c.Demo && r.Method != http.MethodGet && r.Method != http.MethodHead {
			jsonError(w, http.StatusForbidden, "In der Demo nicht möglich.")
			return
		}
		h.account(w, r)
	case p == "/" && get:
		h.servePage(w, r, "board", "Board", h.boardData)
	case p == "/products" && get:
		h.servePage(w, r, "products", "Produkte", h.productsData)
	case p == "/settings" && get:
		h.servePage(w, r, "settings", "Spalten", h.boardData)
	case p == "/settings/update" && get:
		h.servePage(w, r, "update", "Aktualisierung", h.updateData)
	default:
		h.c.API.ServeHTTP(w, r)
	}
}

func pageHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "same-origin")
	w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
}

// ---------------------------------------------------------------- login

type loginView struct {
	Version, CSRF, Username, Error string
	Remember, Demo                 bool
}

// renderLogin shows the login form; its CSRF token is the login cookie (double submit).
func (h *Handler) renderLogin(w http.ResponseWriter, r *http.Request, code int, username, msg string, remember bool) {
	token := randomToken()
	setCookie(w, r, loginCookie, token, 3600)
	var buf bytes.Buffer
	if err := h.login.ExecuteTemplate(&buf, "login", loginView{Version: h.c.Version, CSRF: token,
		Username: username, Error: msg, Remember: remember, Demo: h.c.Demo}); err != nil {
		slog.Error("web: login page", "error", err)
		http.Error(w, "Interner Fehler.", http.StatusInternalServerError)
		return
	}
	pageHeaders(w)
	w.WriteHeader(code)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		h.renderLogin(w, r, http.StatusBadRequest, "", "Die Anmeldung kann nicht gelesen werden.", false)
		return
	}
	username := strings.TrimSpace(r.PostForm.Get("username"))
	remember := r.PostForm.Get("remember") == "1"
	c, err := r.Cookie(loginCookie)
	if err != nil || !equal(r.PostForm.Get("csrf_token"), c.Value) {
		h.renderLogin(w, r, http.StatusForbidden, username, "Das Formular war abgelaufen. Bitte erneut anmelden.", remember)
		return
	}
	addr := h.clientAddr(r)
	if wait := h.c.Sessions.locked(addr); wait > 0 {
		h.renderLogin(w, r, http.StatusTooManyRequests, username, lockedMessage(wait), remember)
		return
	}
	if !h.checkCredentials(username, r.PostForm.Get("password")) {
		h.c.Sessions.failed(addr)
		slog.Warn("web: failed login", "addr", addr)
		h.renderLogin(w, r, http.StatusUnauthorized, username, "Benutzername oder Passwort ist falsch.", remember)
		return
	}
	h.c.Sessions.succeeded(addr)
	token, ss := h.c.Sessions.create(h.c.User, remember, true)
	setCookie(w, r, sessionCookie, token, ss.cookieAge())
	setCookie(w, r, loginCookie, "", -1)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// checkCredentials compares name and password in constant time; both are always checked.
func (h *Handler) checkCredentials(user, password string) bool {
	userOK := equal(user, h.c.User)
	passOK := h.checkPassword(password)
	return userOK && passOK
}

// checkPassword: bcrypt or a constant-time comparison.
func (h *Handler) checkPassword(password string) bool {
	if h.hash != nil {
		return bcrypt.CompareHashAndPassword(h.hash, []byte(password)) == nil
	}
	return equal(password, h.c.Password)
}

func (h *Handler) handleLogout(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	_ = r.ParseForm()
	if ss := h.c.Sessions.lookup(r); ss != nil {
		token := r.PostForm.Get("csrf_token")
		if token == "" {
			token = r.Header.Get("X-CSRF-Token")
		}
		if !equal(token, ss.csrf) {
			http.Error(w, "Die Sitzung ist abgelaufen oder das Formular veraltet. Bitte die Seite neu laden.", http.StatusForbidden)
			return
		}
		h.c.Sessions.end(r)
	}
	setCookie(w, r, sessionCookie, "", -1)
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---------------------------------------------------------------- pages

// view is what the layout needs; Data is the page's own, LoadError the API's answer when the
// first data could not be read.
type view struct {
	Title, Active, User, Initials, CSRF, Version string
	Demo                                         bool
	Nav                                          []navItem
	Data                                         any
	LoadError                                    string
}

// dataFunc reads a page's first data from the API; it returns the API's error message.
type dataFunc func(r *http.Request) (any, string)

func (h *Handler) servePage(w http.ResponseWriter, r *http.Request, key, title string, data dataFunc) {
	ss := h.c.Sessions.lookup(r)
	if ss == nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	active := key
	if key == "update" { // a tab of the settings
		active = "settings"
	}
	v := view{Title: title, Active: active, User: ss.user, CSRF: ss.csrf, Version: h.c.Version, Demo: h.c.Demo, Nav: nav}
	initials := []rune(ss.user)
	if len(initials) > 2 {
		initials = initials[:2]
	}
	v.Initials = strings.ToUpper(string(initials))
	if data != nil {
		v.Data, v.LoadError = data(r)
	}
	var buf bytes.Buffer
	if err := h.pages[key].ExecuteTemplate(&buf, "layout", v); err != nil {
		slog.Error("web: page", "page", key, "error", err)
		http.Error(w, "Interner Fehler.", http.StatusInternalServerError)
		return
	}
	pageHeaders(w)
	_, _ = w.Write(buf.Bytes())
}

func (h *Handler) boardData(r *http.Request) (any, string) {
	var b map[string]any
	if msg := h.get(r, "/api/board", &b); msg != "" {
		return nil, msg
	}
	return b, ""
}

func (h *Handler) updateData(r *http.Request) (any, string) {
	var u map[string]any
	if msg := h.get(r, "/api/update", &u); msg != "" {
		return nil, msg
	}
	return u, ""
}

func (h *Handler) productsData(r *http.Request) (any, string) {
	var p map[string]any
	if msg := h.get(r, "/api/products", &p); msg != "" {
		return nil, msg
	}
	return p, ""
}

// get calls the API in-process with the request's session; the answer lands in v. It returns
// the API's error message ("" on success).
func (h *Handler) get(r *http.Request, path string, v any) string {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, path, nil)
	if err != nil {
		return "Interner Fehler."
	}
	req.Header.Set("Cookie", r.Header.Get("Cookie"))
	req.Header.Set("Accept", "application/json")
	req.RemoteAddr = r.RemoteAddr
	rec := httptest.NewRecorder()
	h.c.API.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &e) != nil || e.Error == "" {
			e.Error = fmt.Sprintf("Fehler %d.", rec.Code)
		}
		return e.Error
	}
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		slog.Error("web: api answer", "path", path, "error", err)
		return "Die Antwort von PK95 PlanBoard ist nicht lesbar."
	}
	return ""
}

// ---------------------------------------------------------------- template functions

func (h *Handler) funcs(icons map[string]string) template.FuncMap {
	return template.FuncMap{
		// icon: an outline icon of the kit (Core's x-icon); sw: stroke width ("" = 1.5)
		"icon": func(name, class, sw string) template.HTML {
			if sw == "" {
				sw = "1.5"
			}
			return template.HTML(`<svg class="w-5 h-5 ` + template.HTMLEscapeString(class) +
				`" fill="none" viewBox="0 0 24 24" stroke="currentColor" stroke-width="` + template.HTMLEscapeString(sw) +
				`" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" d="` +
				template.HTMLEscapeString(icons[name]) + `" /></svg>`)
		},
		// colors: the product colours of the API (api.Colors), in the picker's order
		"colors":     func() []string { return colorOrder },
		"colorLabel": func(c string) string { return colorLabels[c] },
		"dict": func(kv ...any) map[string]any {
			m := map[string]any{}
			for i := 0; i+1 < len(kv); i += 2 {
				m[kv[i].(string)] = kv[i+1]
			}
			return m
		},
	}
}
