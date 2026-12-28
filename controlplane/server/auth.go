package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

const (
	sessionCookie       = "m_factory_session"
	secureSessionCookie = "__Host-m_factory_session"
	sessionMaxAge       = tickets.SessionAbsoluteTTL
)

type authenticatedHandler func(w http.ResponseWriter, r *http.Request, tokenName string)

// Principal describes the authenticated caller attached to a request context.
type Principal struct {
	Kind        string // "user" or "token"
	AuthMethod  string // "gitea" or "token"
	UserID      string
	TokenID     string
	SessionID   string
	Name        string
	Role        string // "admin", "member", or "viewer"
	TokenRole   string // raw token role ("", "operator", "runner")
	TokenScope  string // raw token scope ("", "run", "read")
	GiteaLogin  string
	Email       string
	DisplayName string
	AvatarURL   string
	ViaCookie   bool
}

type principalContextKey struct{}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

func principalFromRequest(r *http.Request) (Principal, bool) {
	p, ok := r.Context().Value(principalContextKey{}).(Principal)
	return p, ok
}

// isHTTPS reports whether the deployment serves HTTPS externally (via
// server.public_url, native TLS config, or a TLS listener).
func isHTTPS(cfg config.Config, r *http.Request) bool {
	return strings.HasPrefix(cfg.Server.PublicURL, "https://") ||
		cfg.Server.TLSCert != "" ||
		(r != nil && r.TLS != nil)
}

// sessionCookieName returns __Host-m_factory_session over HTTPS and
// m_factory_session over plain HTTP.
func sessionCookieName(cfg config.Config, r *http.Request) string {
	if isHTTPS(cfg, r) {
		return secureSessionCookie
	}
	return sessionCookie
}

// publicAuthActive reports whether public-instance hardening rules (such as
// rejecting legacy RoleAll tokens) are active.
func publicAuthActive(cfg config.Config) bool {
	return cfg.Auth.Gitea.Enabled || isPublicNonLoopback(cfg.Server.PublicURL)
}

// hasBearerHeader reports whether the request carries an Authorization: Bearer
// header. Requests with a Bearer header never fall back to session cookies.
func hasBearerHeader(r *http.Request) bool {
	return strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ")
}

// bearerToken reads the bearer token from the Authorization header.
func bearerToken(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

func readSessionCookie(cfg config.Config, r *http.Request) (string, bool) {
	cookie, err := r.Cookie(sessionCookieName(cfg, r))
	if err != nil || cookie.Value == "" {
		return "", false
	}
	return cookie.Value, true
}

// authenticateToken checks the secret of a token, sent as a bearer token or
// to sign in. It is the one place a token's secret is checked. It refuses a
// secret that names no token (401) and, on a public deployment, a legacy
// role-less token (403), whose error asks for a typed token of the kind
// named. It returns the refused legacy token too, for the audit log.
func (s *Server) authenticateToken(ctx context.Context, secret, typed string) (tickets.TokenAuth, int, error) {
	auth, err := s.store.Authenticate(ctx, secret)
	if errors.Is(err, tickets.ErrNotFound) {
		return tickets.TokenAuth{}, http.StatusUnauthorized, errors.New("invalid token")
	}
	if err != nil {
		return tickets.TokenAuth{}, http.StatusInternalServerError, err
	}
	if err := s.refuseLegacyToken(auth.Role, typed); err != nil {
		return auth, http.StatusForbidden, err
	}
	return auth, 0, nil
}

// refuseLegacyToken refuses a legacy role-less token on a public deployment.
func (s *Server) refuseLegacyToken(role, typed string) error {
	if role == tickets.RoleAll && publicAuthActive(s.state().config) {
		return fmt.Errorf("legacy unscoped role-less tokens are disabled on public deployments; create a typed %s token", typed)
	}
	return nil
}

// tokenPrincipal is the caller a bearer token authenticates.
func tokenPrincipal(auth tickets.TokenAuth) Principal {
	return Principal{
		Kind:       "token",
		AuthMethod: tickets.AuthMethodToken,
		TokenID:    auth.ID,
		Name:       auth.Name,
		Role:       tickets.ScopeToUserRole(auth.Scope),
		TokenRole:  auth.Role,
		TokenScope: auth.Scope,
		ViaCookie:  false,
	}
}

func (s *Server) authenticateRequest(r *http.Request) (Principal, int, error) {
	if hasBearerHeader(r) {
		token := bearerToken(r)
		if token == "" {
			return Principal{}, http.StatusUnauthorized, errors.New("a token is required")
		}
		auth, status, err := s.authenticateToken(r.Context(), token, "operator or runner")
		if err != nil {
			return Principal{}, status, err
		}
		return tokenPrincipal(auth), 0, nil
	}

	cfg := s.state().config
	cookieVal, ok := readSessionCookie(cfg, r)
	if !ok {
		return Principal{}, http.StatusUnauthorized, errors.New("a token is required")
	}
	sess, err := s.store.AuthenticateSession(r.Context(), cookieVal)
	if errors.Is(err, tickets.ErrNotFound) {
		return Principal{}, http.StatusUnauthorized, errors.New("invalid token")
	}
	if err != nil {
		return Principal{}, http.StatusInternalServerError, err
	}
	if sess.AuthMethod == tickets.AuthMethodToken {
		if err := s.refuseLegacyToken(sess.TokenRole, "operator or runner"); err != nil {
			return Principal{}, http.StatusForbidden, err
		}
		return Principal{
			Kind:       "token",
			AuthMethod: tickets.AuthMethodToken,
			TokenID:    sess.TokenID,
			SessionID:  sess.SessionID,
			Name:       sess.Name,
			Role:       sess.Role,
			TokenRole:  sess.TokenRole,
			TokenScope: sess.TokenScope,
			ViaCookie:  true,
		}, 0, nil
	}
	return Principal{
		Kind:        "user",
		AuthMethod:  tickets.AuthMethodGitea,
		UserID:      sess.UserID,
		SessionID:   sess.SessionID,
		Name:        sess.Name,
		Role:        sess.Role,
		TokenRole:   tickets.RoleOperator,
		TokenScope:  tickets.RoleToScope(sess.Role),
		GiteaLogin:  sess.GiteaLogin,
		Email:       sess.Email,
		DisplayName: sess.DisplayName,
		AvatarURL:   sess.AvatarURL,
		ViaCookie:   true,
	}, 0, nil
}

// requireToken lets an admin (full operator) caller through.
func (s *Server) requireToken(next authenticatedHandler) http.HandlerFunc {
	return s.requireScope(tickets.ScopeAll, next)
}

// requireScope lets an authenticated operator or human user with at least
// wantScope through.
func (s *Server) requireScope(wantScope string, next authenticatedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, status, err := s.authenticateRequest(r)
		if err != nil {
			writeError(w, status, err)
			return
		}
		if p.Kind == "token" {
			if !tickets.Allows(p.TokenRole, tickets.RoleOperator) {
				writeError(w, http.StatusForbidden, fmt.Errorf("token %q is a %s token and cannot do this; it needs a %s token", p.Name, p.TokenRole, tickets.RoleOperator))
				return
			}
			if !tickets.AllowsScope(p.TokenRole, p.TokenScope, wantScope) {
				need := wantScope
				if need == tickets.ScopeAll {
					need = "full"
				}
				writeError(w, http.StatusForbidden, fmt.Errorf("token %q has scope %q and cannot do this; it needs %s access", p.Name, p.TokenScope, need))
				return
			}
		} else {
			if !tickets.AllowsScope(tickets.RoleOperator, tickets.RoleToScope(p.Role), wantScope) {
				writeError(w, http.StatusForbidden, fmt.Errorf("role %q cannot perform this action", p.Role))
				return
			}
		}
		next(w, r.WithContext(withPrincipal(r.Context(), p)), p.Name)
	}
}

// requireRunner lets a runner's bearer token through. Session cookies are
// ignored on runner endpoints so human sessions can never act as runners.
func (s *Server) requireRunner(next authenticatedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, errors.New("a bearer token is required"))
			return
		}
		auth, status, err := s.authenticateToken(r.Context(), token, "runner")
		if err != nil {
			writeError(w, status, err)
			return
		}
		if !tickets.Allows(auth.Role, tickets.RoleRunner) {
			writeError(w, http.StatusForbidden, fmt.Errorf("token %q is a %s token and cannot do this; it needs a %s token", auth.Name, auth.Role, tickets.RoleRunner))
			return
		}
		next(w, r, auth.Name)
	}
}

// csrfMiddleware enforces Go stdlib net/http.CrossOriginProtection (plus
// explicit Origin: null rejection) on all non-safe requests that are not
// strictly authenticated via Authorization: Bearer.
func (s *Server) csrfMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			next.ServeHTTP(w, r)
			return
		}
		if hasBearerHeader(r) {
			next.ServeHTTP(w, r)
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("Origin")), "null") {
			writeError(w, http.StatusForbidden, errors.New("cross-origin request blocked"))
			return
		}
		if err := s.csrf.Check(r); err != nil {
			writeError(w, http.StatusForbidden, errors.New("cross-origin request blocked"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, value string, maxAge time.Duration) {
	cfg := s.state().config
	https := isHTTPS(cfg, r)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName(cfg, r),
		Value:    value,
		Path:     "/",
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   https,
	})
}

func (s *Server) signIn(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	ip := clientIP(r, cfg.Server.TrustedProxyHops)
	if !s.authLimiter.Allow(ip) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many sign-in attempts; try again shortly"))
		return
	}
	if !cfg.Auth.TokenSigninEnabled() {
		writeError(w, http.StatusForbidden, errors.New("token sign-in is disabled on this instance"))
		return
	}
	var request struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	auth, status, err := s.authenticateToken(r.Context(), request.Token, "operator")
	switch status {
	case http.StatusUnauthorized:
		s.audit(r, "auth.login.denied", "", "", "token", "denied", slog.String("reason", "invalid_token"))
	case http.StatusForbidden:
		s.audit(r, "auth.login.denied", auth.ID, auth.Name, "token", "denied", slog.String("reason", "legacy_role_all"))
	}
	if err != nil {
		writeError(w, status, err)
		return
	}
	if !tickets.Allows(auth.Role, tickets.RoleOperator) {
		s.audit(r, "auth.login.denied", auth.ID, auth.Name, "token", "denied", slog.String("reason", "runner_token"))
		writeError(w, http.StatusForbidden, errors.New("this is a runner's token; sign in with your own, from m-factory token create <your-name>"))
		return
	}
	if !tickets.AllowsScope(auth.Role, auth.Scope, tickets.ScopeAll) {
		s.audit(r, "auth.login.denied", auth.ID, auth.Name, "token", "denied", slog.String("reason", "insufficient_scope"))
		writeError(w, http.StatusForbidden, fmt.Errorf("this token has scope %q and cannot sign in to the web app; sign in with your own, from m-factory token create <your-name>", auth.Scope))
		return
	}
	secret, _, err := s.store.CreateTokenSession(r.Context(), auth.ID, r.UserAgent(), ip)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setSessionCookie(w, r, secret, sessionMaxAge)
	s.audit(r, "auth.login.succeeded", auth.ID, auth.Name, auth.ID, "succeeded", slog.String("method", "token"))
	writeJSON(w, http.StatusOK, map[string]string{"name": auth.Name})
}

func (s *Server) signOut(w http.ResponseWriter, r *http.Request, _ string) {
	if p, ok := principalFromRequest(r); ok && p.SessionID != "" {
		_ = s.store.RevokeSession(r.Context(), p.SessionID)
	}
	s.setSessionCookie(w, r, "", -time.Second)
	w.WriteHeader(http.StatusNoContent)
}
