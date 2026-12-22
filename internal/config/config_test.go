package config

import "testing"

func TestFromEnvTrustedProxies(t *testing.T) {
	t.Setenv("PK95_TRUSTED_PROXIES", "192.0.2.10, 198.51.100.0/24")
	if got := FromEnv().TrustedProxies; got != "192.0.2.10, 198.51.100.0/24" {
		t.Fatalf("standalone: %q", got)
	}
	t.Setenv("PK95_CORE_MODE", "1")
	if got := FromEnv().TrustedProxies; got != "" {
		t.Fatalf("under Core the variable has no effect: %q", got)
	}
	t.Setenv("PK95_CORE_MODE", "")
	t.Setenv("PK95_TRUSTED_PROXIES", "")
	if got := FromEnv().TrustedProxies; got != "" {
		t.Fatalf("default: %q", got)
	}
}
