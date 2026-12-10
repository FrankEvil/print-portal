package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var errNASForbidden = errors.New("this entry cannot read the selected NAS file")

// All mounted-file code paths go through this check BEFORE inspecting the
// requested filename. In a dual-entry FPK, the mount exists in the single
// backend even though Direct must not be allowed to read it.
func (s *Server) resolveNASInput(r *http.Request, raw string) (string, error) {
	if !entryOf(r).mountedFiles {
		return "", errNASForbidden
	}
	if strings.TrimSpace(raw) == "" || !filepath.IsAbs(raw) {
		return "", errNASForbidden
	}
	real, err := filepath.EvalSymlinks(filepath.Clean(raw))
	if err != nil || !s.allowedNASPath(real) {
		return "", errNASForbidden
	}
	info, err := os.Stat(real)
	if err != nil || !info.Mode().IsRegular() {
		return "", errNASForbidden
	}
	// A persistent NAS volume can be mounted at two paths inside the FPK.
	// For an overlapping NAS root, reject the private token even via an alias.
	if s.cfg.DirectConfigDir != "" {
		private, err := os.Stat(s.cfg.DirectConfigDir)
		if err != nil || !private.IsDir() {
			if s.logger != nil {
				s.logger.Printf("rejecting NAS file access: direct config directory unavailable")
			}
			return "", errNASForbidden
		}
		for dir := filepath.Dir(real); ; dir = filepath.Dir(dir) {
			d, err := os.Stat(dir)
			if err != nil || os.SameFile(private, d) {
				return "", errNASForbidden
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	if s.cfg.AdminTokenFile != "" {
		if secret, err := os.Stat(s.cfg.AdminTokenFile); err == nil && os.SameFile(info, secret) {
			return "", errNASForbidden
		}
	}
	return real, nil
}

func requireMountedFiles(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !entryOf(r).mountedFiles {
			writeError(w, 403, "path_forbidden", errNASForbidden.Error())
			return
		}
		next(w, r)
	}
}

func previewID() string {
	var b [16]byte
	// A failed system RNG cannot safely produce preview handles.
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Errorf("preview handle: %w", err))
	}
	return hex.EncodeToString(b[:])
}

func (s *Server) registerPreview(r *http.Request, path, name, origin string) string {
	id := previewID()
	s.previewMu.Lock()
	s.previewSessions[id] = &previewSession{path: path, name: name, lastUsed: time.Now(), scope: entryOf(r).subject, origin: origin}
	s.previewMu.Unlock()
	return id
}

// Copy before unlocking: the expiry sweep and other readers update sessions.
func (s *Server) lookupPreview(r *http.Request, id string) (previewSession, bool) {
	e := entryOf(r)
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	p := s.previewSessions[id]
	if p == nil || e.subject == "" || p.scope != e.subject || (p.origin == "nas" && !e.mountedFiles) {
		return previewSession{}, false
	}
	p.lastUsed = time.Now()
	return *p, true
}
