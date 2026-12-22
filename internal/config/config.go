// Package config reads the process environment.
package config

import (
	"os"
	"strings"
)

// Env is the process environment.
type Env struct {
	Listen    string // PK95PLANBOARD_LISTEN
	DataDir   string // PK95PLANBOARD_DATA_DIR
	Token     string // PK95PLANBOARD_TOKEN: API token for scripts (at least 32 characters)
	CoreMode  bool   // PK95_CORE_MODE=1: runs under PK95 Core
	CoreToken string // PK95_CORE_TOKEN
	Demo      bool   // PK95_DEMO: sample data in a temporary directory, login demo / pk95-demo-2026

	// The web interface (internal/web): on with a password, or in demo mode.
	UIUser         string // PK95_UI_USER, default admin
	UIPassword     string // PK95_UI_PASSWORD
	UIPasswordHash string // PK95_UI_PASSWORD_HASH (bcrypt), wins over UIPassword
	UIURL          string // PK95_UI_URL, the interface's HTTPS address (passkeys)
	TrustedProxies string // PK95_TRUSTED_PROXIES, see web.Config; ignored in Core mode
}

// Demo login (ui-kit README → Demo mode).
const (
	DemoUser     = "demo"
	DemoPassword = "pk95-demo-2026"
)

// UIEnabled reports whether the web interface runs: with a password or in demo mode.
func (e Env) UIEnabled() bool { return e.UIPassword != "" || e.UIPasswordHash != "" }

// FromEnv reads the environment. Demo mode replaces the login with the demo login and is
// ignored under Core.
func FromEnv() Env {
	e := Env{
		Listen:    getenv("PK95PLANBOARD_LISTEN", "0.0.0.0:8095"),
		DataDir:   getenv("PK95PLANBOARD_DATA_DIR", "/var/lib/pk95planboard"),
		Token:     os.Getenv("PK95PLANBOARD_TOKEN"),
		CoreMode:  os.Getenv("PK95_CORE_MODE") == "1",
		CoreToken: os.Getenv("PK95_CORE_TOKEN"),

		UIUser:         strings.TrimSpace(getenv("PK95_UI_USER", "admin")),
		UIPassword:     os.Getenv("PK95_UI_PASSWORD"),
		UIPasswordHash: strings.TrimSpace(os.Getenv("PK95_UI_PASSWORD_HASH")),
		UIURL:          strings.TrimSpace(os.Getenv("PK95_UI_URL")),
		TrustedProxies: os.Getenv("PK95_TRUSTED_PROXIES"),
	}
	if e.CoreMode {
		e.TrustedProxies = ""
	}
	if truthy(os.Getenv("PK95_DEMO")) && !e.CoreMode {
		e.Demo = true
		e.UIUser, e.UIPassword, e.UIPasswordHash = DemoUser, DemoPassword, ""
	}
	return e
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
