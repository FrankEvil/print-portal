package config

import (
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode"
)

func (c *Config) loadWebSettings() {
	c.AdminTokenFile = strings.TrimSpace(os.Getenv("ADMIN_TOKEN_FILE"))
	if c.AdminTokenFile != "" {
		switch {
		case c.AdminToken != "":
			c.secretError = "ADMIN_TOKEN and ADMIN_TOKEN_FILE are mutually exclusive"
		default:
			c.AdminToken, c.secretError = readTokenFile(c.AdminTokenFile)
		}
	}
	if c.AuthMode != "fnos" {
		return
	}
	flag := strings.TrimSpace(os.Getenv("PRINT_PORTAL_DIRECT_ENABLED"))
	if flag == "" {
		return
	}
	active, err := strconv.ParseBool(flag)
	if err != nil {
		c.directError = "invalid PRINT_PORTAL_DIRECT_ENABLED"
		return
	}
	c.DirectEnabled = active
	c.DirectPublicURL = strings.TrimSpace(os.Getenv("PRINT_PORTAL_DIRECT_PUBLIC_URL"))
}

func readTokenFile(name string) (string, string) {
	// Never log the token, its file contents or an OS error containing the path.
	s, err := os.Stat(name)
	if err != nil || !s.Mode().IsRegular() || s.Size() > 4096 {
		return "", "ADMIN_TOKEN_FILE must be a small readable regular file"
	}
	f, err := os.Open(name)
	if err != nil {
		return "", "cannot read ADMIN_TOKEN_FILE"
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 {
		return "", "cannot read ADMIN_TOKEN_FILE"
	}
	token := strings.TrimSpace(string(b))
	if token == "" || strings.IndexFunc(token, unicode.IsControl) >= 0 {
		return "", "invalid ADMIN_TOKEN_FILE contents"
	}
	return token, ""
}

// Validating startup configuration does not make the optional fnOS direct
// entrance mandatory: a bad direct setting disables it, not the gateway.
func (c Config) ValidateWeb() error {
	switch c.AuthMode {
	case "token":
		if c.secretError != "" {
			return errors.New(c.secretError)
		}
		if strings.TrimSpace(c.AdminToken) == "" {
			return errors.New("a non-empty ADMIN_TOKEN or ADMIN_TOKEN_FILE is required in token mode")
		}
	case "fnos":
		if c.SocketPath == "" {
			return errors.New("PRINTD_SOCKET is required in fnos mode")
		}
		prefix := strings.TrimSuffix(c.FnOSPrefix, "/")
		if !strings.HasPrefix(prefix, "/") || strings.HasPrefix(prefix, "//") || path.Clean(prefix) != prefix || strings.ContainsAny(prefix, "\\?#%<>\x22\x27") || strings.IndexFunc(prefix, unicode.IsControl) >= 0 {
			return errors.New("invalid PRINT_PORTAL_FNOS_PREFIX")
		}
	default:
		return errors.New("PRINT_PORTAL_AUTH_MODE must be token or fnos")
	}
	return nil
}

// DirectStatus reports the fnOS opt-in only. Standalone token deployments are
// a distinct entry and never consult this flag. Reasons are safe to log.
func (c Config) DirectStatus() (bool, string) {
	if c.AuthMode != "fnos" {
		return false, ""
	}
	if c.directError != "" {
		return false, c.directError
	}
	if !c.DirectEnabled {
		return false, ""
	}
	if c.secretError != "" {
		return false, c.secretError
	}
	if len(c.AdminToken) < 32 || strings.TrimSpace(c.AdminToken) != c.AdminToken || strings.IndexFunc(c.AdminToken, unicode.IsControl) >= 0 {
		return false, "direct entry requires a strong ADMIN_TOKEN (at least 32 bytes)"
	}
	host, _, err := net.SplitHostPort(c.Addr)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		return false, "fnos direct entry requires a loopback PRINTD_ADDR"
	}
	if c.DirectPublicURL != "" {
		u, err := url.Parse(c.DirectPublicURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(c.DirectPublicURL, "#") || (u.EscapedPath() != "" && u.EscapedPath() != "/") {
			return false, "PRINT_PORTAL_DIRECT_PUBLIC_URL must be an HTTPS origin"
		}
	}
	return true, ""
}
