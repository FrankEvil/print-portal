package api

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
)

// entryPolicy is selected once per listener, never from the request's Host,
// request path or identity headers. Both listeners share the same business mux.
type entryPolicy struct {
	mode, basePath                             string
	gateway, disabled, nasPicker, mountedFiles bool
}
type principal struct {
	subject string
	admin   bool
}
type entryState struct {
	entryPolicy
	principal
}
type entryKey struct{}

func entryOf(r *http.Request) entryState {
	e, _ := r.Context().Value(entryKey{}).(entryState)
	return e
}

func (s *Server) listenerPolicy(socket bool) entryPolicy {
	switch s.cfg.AuthMode {
	case "token":
		return entryPolicy{mode: "token", basePath: "/", mountedFiles: strings.TrimSpace(s.cfg.NASRoots) != ""}
	case "fnos":
		if socket {
			prefix := strings.TrimRight(s.cfg.FnOSPrefix, "/")
			return entryPolicy{mode: "fnos", basePath: prefix + "/", gateway: true, nasPicker: true, mountedFiles: true}
		}
		if ok, _ := s.cfg.DirectStatus(); ok {
			return entryPolicy{mode: "token", basePath: "/"}
		}
	}
	return entryPolicy{mode: "fnos", basePath: "/", disabled: true}
}

// Handler is always for TCP; SocketHandler only for the trusted Unix listener.
func (s *Server) Handler() http.Handler       { return s.handlerFor(s.listenerPolicy(false)) }
func (s *Server) SocketHandler() http.Handler { return s.handlerFor(s.listenerPolicy(true)) }

func (s *Server) handlerFor(p entryPolicy) http.Handler {
	return s.loggingMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state := entryState{entryPolicy: p}
		if p.gateway {
			if uid := strings.TrimSpace(r.Header.Get("X-Trim-Userid")); uid != "" {
				state.principal = principal{subject: "gateway:" + uid, admin: r.Header.Get("X-Trim-Isadmin") == "true"}
			}
		} else if !p.disabled && matchToken(s.cfg.AdminToken, tokenFromRequest(r)) {
			state.principal = principal{subject: "direct:admin", admin: true}
		}
		// Clone rather than mutate the original request/headers. Only this
		// boundary interprets identity headers.
		r = r.Clone(context.WithValue(r.Context(), entryKey{}, state))
		for _, k := range []string{"X-Trim-Userid", "X-Trim-Isadmin", "Authorization", "X-Admin-Token"} {
			r.Header.Del(k)
		}
		if p.gateway {
			prefix := strings.TrimSuffix(p.basePath, "/")
			if prefix != "" && (r.URL.Path == prefix || strings.HasPrefix(r.URL.Path, prefix+"/")) {
				escaped := r.URL.EscapedPath()
				r.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
				if r.URL.Path == "" {
					r.URL.Path = "/"
				}
				r.URL.RawPath = ""
				if strings.HasPrefix(escaped, prefix+"/") {
					r.URL.RawPath = strings.TrimPrefix(escaped, prefix)
				}
			}
		}
		path := r.URL.Path
		if strings.HasPrefix(path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			if path != "/api/auth/config" && path != "/api/auth/login" && state.subject == "" {
				if p.disabled {
					writeError(w, 401, "fnos_gateway_required", "请从 fnOS 应用中心打开")
				} else {
					writeError(w, 401, "unauthorized", "authentication required")
				}
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	}))
}

func matchToken(expected, provided string) bool {
	return expected != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) == 1
}

func tokenFromRequest(r *http.Request) string {
	if v := r.Header.Get("X-Admin-Token"); v != "" {
		return v
	}
	v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return v
}

func (s *Server) admin(pattern string, h http.HandlerFunc) { s.mux.Handle(pattern, s.requireAdmin(h)) }

func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e := entryOf(r)
		if e.subject == "" {
			writeError(w, 401, "unauthorized", "authentication required")
			return
		}
		if !e.admin {
			writeError(w, 403, "forbidden", "administrator required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleAuthConfig(w http.ResponseWriter, r *http.Request) {
	e := entryOf(r)
	writeJSON(w, 200, map[string]any{"mode": e.mode, "token_login": e.mode == "token" && !e.disabled, "auth_required": true, "base_path": e.basePath, "capabilities": map[string]bool{"nas_picker": e.nasPicker}})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	e := entryOf(r)
	if e.mode != "token" || e.disabled {
		writeError(w, http.StatusBadRequest, "not_supported", "fnOS authentication is handled by the gateway")
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &body); err != nil {
		writeError(w, 400, "invalid_json", "invalid token request")
		return
	}
	if !matchToken(s.cfg.AdminToken, body.Token) {
		writeError(w, 401, "unauthorized", "invalid token")
		return
	}
	writeJSON(w, 200, map[string]string{"status": "ok"})
}
