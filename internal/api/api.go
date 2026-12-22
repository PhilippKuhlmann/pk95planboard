// Package api is the HTTP API of PK95 PlanBoard (docs/api.md): the board, its cards, products and
// columns as JSON. Scripts and PK95 Core call it with a bearer token, the web interface with its
// session cookie and CSRF header.
package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"pk95planboard/internal/store"
	"pk95planboard/internal/update"
)

const (
	minTokenLen = 32
	maxBody     = 1 << 20
)

// Deps are the API's collaborators.
type Deps struct {
	Version string
	Token   string // PK95_CORE_TOKEN under Core, PK95PLANBOARD_TOKEN standalone
	Store   *store.Store
	Demo    bool
	// Session lets the web interface call /api/* with its session cookie instead of the
	// token; nil without the interface. /core/* always needs the token.
	Session SessionAuth
	// Update is Einstellungen → Aktualisierung; nil under Core, which updates the app itself.
	Update *update.Manager
}

// SessionAuth checks the session of the web interface.
type SessionAuth interface {
	// Authorize reports whether r carries a valid session and, for a state-changing method,
	// the session's CSRF token in X-CSRF-Token.
	Authorize(r *http.Request) (signedIn, csrfOK bool)
}

// API serves the routes.
type API struct {
	d         Deps
	tokenHash [32]byte
	tokenOK   bool
	mux       *http.ServeMux
}

// New builds the handler.
func New(d Deps) *API {
	a := &API{d: d, mux: http.NewServeMux()}
	if len(d.Token) >= minTokenLen {
		a.tokenHash = sha256.Sum256([]byte(d.Token))
		a.tokenOK = true
	}
	a.routes()
	return a
}

func (a *API) routes() {
	m := a.mux
	m.HandleFunc("GET /core/health", a.handleHealth)
	m.HandleFunc("GET /core/manifest", a.auth(a.handleManifest))
	m.HandleFunc("POST /core/backup/prepare", a.auth(a.handleBackupPrepare))

	m.HandleFunc("GET /api/board", a.apiAuth(a.handleBoard))
	m.HandleFunc("GET /api/labels", a.apiAuth(a.handleLabels))

	m.HandleFunc("GET /api/products", a.apiAuth(a.handleProducts))
	m.HandleFunc("POST /api/products", a.apiAuth(a.handleProductCreate))
	m.HandleFunc("GET /api/products/{id}", a.apiAuth(a.handleProduct))
	m.HandleFunc("PUT /api/products/{id}", a.apiAuth(a.handleProductUpdate))
	m.HandleFunc("DELETE /api/products/{id}", a.apiAuth(a.handleProductDelete))

	m.HandleFunc("GET /api/columns", a.apiAuth(a.handleColumns))
	m.HandleFunc("POST /api/columns", a.apiAuth(a.handleColumnCreate))
	m.HandleFunc("PUT /api/columns/order", a.apiAuth(a.handleColumnOrder))
	m.HandleFunc("PUT /api/columns/{id}", a.apiAuth(a.handleColumnUpdate))
	m.HandleFunc("DELETE /api/columns/{id}", a.apiAuth(a.handleColumnDelete))

	m.HandleFunc("POST /api/cards", a.apiAuth(a.handleCardCreate))
	m.HandleFunc("GET /api/cards/{id}", a.apiAuth(a.handleCard))
	m.HandleFunc("PUT /api/cards/{id}", a.apiAuth(a.handleCardUpdate))
	m.HandleFunc("DELETE /api/cards/{id}", a.apiAuth(a.handleCardDelete))
	m.HandleFunc("POST /api/cards/{id}/move", a.apiAuth(a.handleCardMove))

	m.HandleFunc("GET /api/update", a.apiAuth(a.withUpdate(a.handleUpdate)))
	m.HandleFunc("PUT /api/update", a.apiAuth(a.withUpdate(a.handleUpdateOptions)))
	m.HandleFunc("POST /api/update/check", a.apiAuth(a.withUpdate(a.handleUpdateCheck)))
	m.HandleFunc("POST /api/update/install", a.apiAuth(a.withUpdate(a.handleUpdateInstall)))

	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "Nicht gefunden.")
	})
}

// ServeHTTP adds the body limit and a debug access log without query strings.
func (a *API) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	start := time.Now()
	a.mux.ServeHTTP(rec, r)
	if r.URL.Path != "/core/health" {
		slog.Debug("http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// ---------------------------------------------------------------- auth

// validBearer compares in constant time (over SHA-256, so the length does not leak).
func (a *API) validBearer(r *http.Request) bool {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	token = strings.TrimSpace(token)
	got := sha256.Sum256([]byte(token))
	match := subtle.ConstantTimeCompare(got[:], a.tokenHash[:]) == 1
	return match && a.tokenOK && len(token) >= minTokenLen
}

// ValidBearer reports whether r carries the API token. The MCP endpoint admits only that.
func (a *API) ValidBearer(r *http.Request) bool { return a.validBearer(r) }

func (a *API) auth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !a.validBearer(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="pk95planboard"`)
			writeError(w, http.StatusUnauthorized, "Nicht angemeldet.")
			return
		}
		h(w, r)
	}
}

// apiAuth admits the token or, with the web interface, its session; a state-changing request
// with a session also needs the CSRF header.
func (a *API) apiAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.validBearer(r) {
			h(w, r)
			return
		}
		if a.d.Session != nil {
			signedIn, csrfOK := a.d.Session.Authorize(r)
			switch {
			case signedIn && (safeMethod(r.Method) || csrfOK):
				h(w, r)
				return
			case signedIn:
				writeError(w, http.StatusForbidden, "Die Sitzung ist abgelaufen oder das Formular veraltet. Bitte die Seite neu laden.")
				return
			}
		}
		w.Header().Set("WWW-Authenticate", `Bearer realm="pk95planboard"`)
		writeError(w, http.StatusUnauthorized, "Nicht angemeldet.")
	}
}

func safeMethod(m string) bool { return m == http.MethodGet || m == http.MethodHead }

// ---------------------------------------------------------------- helpers

func tooLarge(w http.ResponseWriter, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		writeError(w, http.StatusRequestEntityTooLarge, "Die Anfrage ist zu groß (höchstens 1 MiB).")
		return
	}
	writeError(w, http.StatusBadRequest, "Die Anfrage kann nicht gelesen werden.")
}

// decode reads a JSON body into v. false: an error answer was written.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		tooLarge(w, err)
		return false
	}
	if len(bytes.TrimSpace(b)) == 0 {
		writeError(w, http.StatusBadRequest, "Inhalt fehlt.")
		return false
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "Bitte Content-Type: application/json senden.")
		return false
	}
	return decodeJSON(w, b, v)
}

// decodeJSON unmarshals an already read body into v; on an error it answers and returns false.
func decodeJSON(w http.ResponseWriter, b []byte, v any) bool {
	if err := json.Unmarshal(b, v); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			writeFields(w, map[string]string{te.Field: "Falscher Typ."})
			return false
		}
		writeError(w, http.StatusBadRequest, "Ungültiges JSON.")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	if v != nil {
		_ = json.NewEncoder(w).Encode(v)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeFields(w http.ResponseWriter, fields map[string]string) {
	writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "Bitte Eingaben prüfen.", "fields": fields})
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusNotFound, "Nicht gefunden.")
		return 0, false
	}
	return id, true
}

// storeError answers an error of the store: not found or internal.
func storeError(w http.ResponseWriter, err error, what string) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, what+" gibt es nicht (mehr).")
		return
	}
	slog.Error("api", "error", err)
	writeError(w, http.StatusInternalServerError, "Interner Fehler.")
}

// ---------------------------------------------------------------- Core routes

// Manifest is the answer of GET /core/manifest (PK95 Core docs/app-protocol.md).
type Manifest struct {
	ID           string     `json:"id"`
	Name         string     `json:"name"`
	Version      string     `json:"version"`
	Protocol     int        `json:"protocol"`
	Icon         string     `json:"icon"`
	Menu         []MenuItem `json:"menu"`
	Capabilities []string   `json:"capabilities"`
	Events       []string   `json:"events"`
}

// MenuItem is one page in Core's sidebar.
type MenuItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
}

// Menu is the app's pages, the same in Core and in the own interface.
var Menu = []MenuItem{
	{"board", "Board", "board"},
	{"products", "Produkte", "box"},
	{"settings", "Einstellungen", "cog"},
}

func (a *API) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := a.d.Store.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "Datenbank nicht erreichbar.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": a.d.Version})
}

func (a *API) handleManifest(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, Manifest{ID: "planboard", Name: "PK95 PlanBoard", Version: a.d.Version, Protocol: 1,
		Icon: "board", Menu: Menu, Capabilities: []string{"backup"}, Events: []string{}})
}

func (a *API) handleBackupPrepare(w http.ResponseWriter, r *http.Request) {
	if err := a.d.Store.Checkpoint(); err != nil {
		slog.Error("backup prepare", "error", err)
		writeError(w, http.StatusInternalServerError, "Die Datenbank konnte nicht gesichert werden.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
