package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFnOSDirectConfiguration(t *testing.T) {
	key := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, flag, token, url, addr string
		active, warned               bool
	}{
		{"default", "", "", "", "", false, false},
		{"valid", "true", key, "https://print.example.test", "", true, false},
		{"valid 6-char secret", "true", "aB3#9x", "", "", true, false},
		{"valid http origin", "true", key, "http://192.168.2.30:8088", "", true, false},
		{"valid wide bind", "true", key, "", "0.0.0.0:8088", true, false},
		{"closed", "false", "", "", "", false, false},
		{"wrong flag", "yes", key, "", "", false, true},
		{"no secret", "true", "", "", "", false, true},
		{"short secret", "true", "small", "", "", false, true},
		{"url bad scheme", "true", key, "ftp://example.test", "", false, true},
		{"url not origin", "true", key, "https://example.test/extra", "", false, true},
		{"url has user", "true", key, "https://alice@example.test", "", false, true},
		{"invalid addr", "true", key, "", "not-a-host-port", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PRINT_PORTAL_AUTH_MODE", "fnos")
			t.Setenv("PRINTD_SOCKET", "/unused/app.sock")
			t.Setenv("PRINTD_ADDR", "127.0.0.1:8088")
			if tc.addr != "" {
				t.Setenv("PRINTD_ADDR", tc.addr)
			}
			t.Setenv("PRINT_PORTAL_DIRECT_ENABLED", tc.flag)
			t.Setenv("ADMIN_TOKEN", tc.token)
			t.Setenv("ADMIN_TOKEN_FILE", "")
			t.Setenv("PRINT_PORTAL_DIRECT_PUBLIC_URL", tc.url)
			c := Load()
			if err := c.ValidateWeb(); err != nil {
				t.Fatal(err)
			}
			got, warning := c.DirectStatus()
			if got != tc.active || (warning != "") != tc.warned {
				t.Fatalf("got active=%v reason=%q", got, warning)
			}
			if strings.Contains(warning, key) {
				t.Fatal("leaked secret in diagnostic")
			}
		})
	}
}

func TestTokenFileAndLegacyStandalone(t *testing.T) {
	t.Setenv("PRINT_PORTAL_AUTH_MODE", "token")
	t.Setenv("PRINT_PORTAL_DIRECT_ENABLED", "true")
	key := strings.Repeat("z", 40)
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(key+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_TOKEN_FILE", path)
	t.Setenv("ADMIN_TOKEN", "")
	c := Load()
	if err := c.ValidateWeb(); err != nil || c.AdminToken != key {
		t.Fatal("valid mounted secret should work", err)
	}
	if active, _ := c.DirectStatus(); active {
		t.Fatal("standalone must not use fnOS opt-in configuration")
	}
	t.Setenv("ADMIN_TOKEN", "explicit")
	if err := Load().ValidateWeb(); err == nil {
		t.Fatal("conflicting secret sources must fail")
	}
	t.Setenv("ADMIN_TOKEN_FILE", "")
	if err := Load().ValidateWeb(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_TOKEN", "")
	if err := Load().ValidateWeb(); err == nil {
		t.Fatal("standalone cannot open without credentials")
	}
	t.Setenv("PRINT_PORTAL_AUTH_MODE", "unexpected")
	if err := Load().ValidateWeb(); err == nil {
		t.Fatal("unknown mode must fail")
	}
}
