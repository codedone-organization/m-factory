package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

const (
	oauthCookie       = "m_factory_oauth"
	secureOAuthCookie = "__Host-m_factory_oauth"
)

func oauthCookieName(cfg config.Config, r *http.Request) string {
	if isHTTPS(cfg, r) {
		return secureOAuthCookie
	}
	return oauthCookie
}

func (s *Server) setOAuthCookie(w http.ResponseWriter, r *http.Request, value string, maxAge time.Duration) {
	cfg := s.state().config
	http.SetCookie(w, &http.Cookie{
		Name:     oauthCookieName(cfg, r),
		Value:    value,
		Path:     "/",
		MaxAge:   int(maxAge.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(cfg, r),
	})
}

func readOAuthCookie(cfg config.Config, r *http.Request) (string, bool) {
	cookie, err := r.Cookie(oauthCookieName(cfg, r))
	if err != nil || cookie.Value == "" {
		return "", false
	}
	return cookie.Value, true
}

func randomBase64URL(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sanitizeReturnTo allows only safe relative paths starting with "/" and
// rejects protocol-relative ("//"), backslash, and control characters.
func sanitizeReturnTo(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return "/"
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '\\' || c < 0x20 || c == 0x7f {
			return "/"
		}
	}
	return raw
}

func (s *Server) authStatus(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	_, _, err := s.authenticateRequest(r)
	methods := []string{}
	if cfg.Auth.Gitea.Enabled {
		methods = append(methods, "gitea")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":        err == nil,
		"methods":              methods,
		"token_signin_enabled": cfg.Auth.TokenSigninEnabled(),
		"gitea_url":            cfg.Gitea.URL,
		"forge_urls":           forgeURLs(cfg),
		// language is server.language, so pages, sign-in included, open in it
		// unless the browser chose its own.
		"language": cfg.Server.EffectiveLanguage(),
	})
}

// forgeURLs is the web address of each code host config.yaml sets up, by
// kind, so pages can link a job's pull request on the host it lives on.
func forgeURLs(cfg config.Config) map[string]string {
	urls := map[string]string{}
	for _, section := range cfg.Forges() {
		urls[string(section.ForgeKind())] = section.URL
	}
	return urls
}

func (s *Server) getMe(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := principalFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, errors.New("a token is required"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	cfg := s.state().config
	giteaURL, urls := cfg.Gitea.URL, forgeURLs(cfg)
	if p.AuthMethod == tickets.AuthMethodGitea {
		writeJSON(w, http.StatusOK, map[string]any{
			"auth_method": p.AuthMethod,
			"role":        p.Role,
			"version":     s.version,
			"gitea_url":   giteaURL,
			"forge_urls":  urls,
			"user": map[string]any{
				"id":          p.UserID,
				"gitea_login": p.GiteaLogin,
				"name":        p.DisplayName,
				"email":       p.Email,
				"avatar_url":  p.AvatarURL,
			},
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"auth_method": tickets.AuthMethodToken,
		"role":        p.Role,
		"version":     s.version,
		"gitea_url":   giteaURL,
		"forge_urls":  urls,
		"token_name":  p.Name,
	})
}

type sessionView struct {
	ID         string    `json:"id"`
	AuthMethod string    `json:"auth_method"`
	UserAgent  string    `json:"user_agent"`
	IPAddress  string    `json:"ip_address"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	Current    bool      `json:"current"`
}

func (s *Server) listMySessions(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := principalFromRequest(r)
	if !ok || !p.ViaCookie {
		writeError(w, http.StatusForbidden, errors.New("sessions are only available to browser sessions"))
		return
	}
	var (
		sessions []tickets.Session
		err      error
	)
	if p.UserID != "" {
		sessions, err = s.store.ListActiveSessionsForUser(r.Context(), p.UserID)
	} else {
		sessions, err = s.store.ListActiveSessionsForToken(r.Context(), p.TokenID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	views := make([]sessionView, 0, len(sessions))
	for _, sess := range sessions {
		views = append(views, sessionView{
			ID:         sess.ID,
			AuthMethod: sess.AuthMethod,
			UserAgent:  sess.UserAgent,
			IPAddress:  sess.IPAddress,
			CreatedAt:  sess.CreatedAt,
			LastSeenAt: sess.LastSeenAt,
			Current:    sess.ID == p.SessionID,
		})
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"sessions": views})
}

func (s *Server) revokeMySession(w http.ResponseWriter, r *http.Request, _ string) {
	p, ok := principalFromRequest(r)
	if !ok || !p.ViaCookie {
		writeError(w, http.StatusForbidden, errors.New("sessions are only available to browser sessions"))
		return
	}
	id := r.PathValue("id")
	if err := s.store.RevokeSessionForOwner(r.Context(), id, p.UserID, p.TokenID); errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, errors.New("session not found"))
		return
	} else if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if id == p.SessionID {
		s.setSessionCookie(w, r, "", -time.Second)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) prepareInvite(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	if !cfg.Auth.Gitea.Enabled {
		writeError(w, http.StatusNotFound, errors.New("sign-in with Gitea is not enabled on this instance"))
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	inv, err := s.store.ValidateInviteSecret(r.Context(), req.Token)
	if errors.Is(err, tickets.ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "This invite link is invalid or has expired."})
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	// Persist invite_id in an OAuth transaction cookie so /auth/gitea/start
	// picks it up without ever placing invite secrets in URLs or logs.
	cookieSecret, err := s.store.CreateOAuthTransaction(r.Context(), "gitea", "", "", "/", inv.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setOAuthCookie(w, r, cookieSecret, tickets.OAuthTransactionTTL)
	hint := "gitea:" + inv.GiteaLogin
	if inv.GiteaLogin == "" {
		hint = inv.Email
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":       true,
		"role":        inv.Role,
		"target_hint": hint,
		"start_url":   "/auth/gitea/start",
	})
}

func (s *Server) giteaOAuthStart(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	if !cfg.Auth.Gitea.Enabled {
		writeError(w, http.StatusNotFound, errors.New("sign-in with Gitea is not enabled on this instance"))
		return
	}
	returnTo := sanitizeReturnTo(r.URL.Query().Get("return_to"))

	// Preserve any invite_id staged by POST /api/v1/invites/prepare.
	var inviteID string
	if existing, ok := readOAuthCookie(cfg, r); ok {
		if prepared, err := s.store.ConsumeOAuthTransaction(r.Context(), existing); err == nil && prepared.InviteID != "" {
			inviteID = prepared.InviteID
		}
	}

	state, err := randomBase64URL(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	verifier, err := randomBase64URL(32)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	cookieSecret, err := s.store.CreateOAuthTransaction(r.Context(), "gitea", state, verifier, returnTo, inviteID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setOAuthCookie(w, r, cookieSecret, tickets.OAuthTransactionTTL)

	oauthBase := s.signInBase(cfg)
	callbackURL := strings.TrimRight(cfg.Server.PublicURL, "/") + "/auth/gitea/callback"
	params := url.Values{
		"client_id":             {cfg.Auth.Gitea.ClientID},
		"redirect_uri":          {callbackURL},
		"scope":                 {"read:user"},
		"state":                 {state},
		"code_challenge":        {pkceS256Challenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, strings.TrimRight(oauthBase, "/")+"/login/oauth/authorize?"+params.Encode(), http.StatusFound)
}

func (s *Server) giteaOAuthCallback(w http.ResponseWriter, r *http.Request) {
	cfg := s.state().config
	if !s.authLimiter.Allow(clientIP(r, cfg.Server.TrustedProxyHops)) {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, errors.New("too many attempts; try again shortly"))
		return
	}
	if !cfg.Auth.Gitea.Enabled {
		writeError(w, http.StatusNotFound, errors.New("sign-in with Gitea is not enabled on this instance"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	// Always clear the single-use OAuth transaction cookie.
	cookieSecret, hasCookie := readOAuthCookie(cfg, r)
	s.setOAuthCookie(w, r, "", -time.Second)

	if errParam := strings.TrimSpace(r.URL.Query().Get("error")); errParam != "" {
		if hasCookie {
			_, _ = s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
		}
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "oauth_denied"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_denied", http.StatusFound)
		return
	}
	if !hasCookie {
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "missing_transaction"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_failed", http.StatusFound)
		return
	}
	tx, err := s.store.ConsumeOAuthTransaction(r.Context(), cookieSecret)
	if err != nil || tx.State == "" || tx.PKCEVerifier == "" {
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "invalid_transaction"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_failed", http.StatusFound)
		return
	}
	gotState := r.URL.Query().Get("state")
	if subtle.ConstantTimeCompare([]byte(gotState), []byte(tx.State)) != 1 {
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "state_mismatch"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_failed", http.StatusFound)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "missing_code"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_failed", http.StatusFound)
		return
	}

	profile, err := s.fetchGiteaOAuthProfile(r.Context(), cfg, code, tx.PKCEVerifier)
	if err != nil {
		s.audit(r, "auth.login.denied", "", "", "gitea", "denied", slog.String("reason", "oauth_exchange_failed"))
		http.Redirect(w, r, "/#/sign-in?error=oauth_failed", http.StatusFound)
		return
	}

	resolved, err := s.store.ResolveGiteaLogin(r.Context(), profile, cfg.Auth.BootstrapAdmin, tx.InviteID)
	if errors.Is(err, tickets.ErrUserDisabled) {
		s.audit(r, "auth.login.denied", resolved.User.ID, resolved.User.GiteaLogin, "gitea:"+profile.Login, "denied", slog.String("reason", "disabled"))
		http.Redirect(w, r, "/#/sign-in?error=disabled", http.StatusFound)
		return
	}
	if errors.Is(err, tickets.ErrNotInvited) {
		s.audit(r, "auth.login.denied", "", profile.Login, "gitea:"+profile.Login, "denied", slog.String("reason", "not_invited"))
		http.Redirect(w, r, "/#/sign-in?error=not_invited", http.StatusFound)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	sessionSecret, _, err := s.store.CreateUserSession(r.Context(), resolved.User.ID, r.UserAgent(), clientIP(r, cfg.Server.TrustedProxyHops))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	s.setSessionCookie(w, r, sessionSecret, sessionMaxAge)

	switch resolved.Outcome {
	case "bootstrapped":
		s.audit(r, "member.bootstrapped", resolved.User.ID, resolved.User.GiteaLogin, resolved.User.ID, "succeeded", slog.String("role", resolved.User.Role))
	case "invited":
		s.audit(r, "invite.accepted", resolved.User.ID, resolved.User.GiteaLogin, resolved.InviteID, "succeeded", slog.String("role", resolved.User.Role))
	}
	s.audit(r, "auth.login.succeeded", resolved.User.ID, resolved.User.GiteaLogin, resolved.User.ID, "succeeded", slog.String("method", "gitea"))

	http.Redirect(w, r, sanitizeReturnTo(tx.ReturnTo), http.StatusFound)
}

// signInBase is the Gitea instance people sign in on: gitea.url, unless a test
// replaced it.
func (s *Server) signInBase(cfg config.Config) string {
	if s.oauthBase != "" {
		return s.oauthBase
	}
	return cfg.Gitea.URL
}

func (s *Server) fetchGiteaOAuthProfile(ctx context.Context, cfg config.Config, code, pkceVerifier string) (tickets.GiteaProfile, error) {
	httpClient := s.oauthHTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	oauthBase := s.signInBase(cfg)
	apiBase := strings.TrimRight(oauthBase, "/") + "/api/v1"

	callbackURL := strings.TrimRight(cfg.Server.PublicURL, "/") + "/auth/gitea/callback"
	form := url.Values{
		"client_id":     {cfg.Auth.Gitea.ClientID},
		"client_secret": {cfg.Auth.Gitea.ClientSecret},
		"code":          {code},
		"redirect_uri":  {callbackURL},
		"code_verifier": {pkceVerifier},
	}
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(oauthBase, "/")+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.Header.Set("Accept", "application/json")
	tokenReq.Header.Set("User-Agent", "m-factory")

	tokenResp, err := httpClient.Do(tokenReq)
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	defer tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusOK {
		return tickets.GiteaProfile{}, fmt.Errorf("gitea token exchange status %d", tokenResp.StatusCode)
	}
	var tokenBody struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(tokenResp.Body, 64<<10)).Decode(&tokenBody); err != nil {
		return tickets.GiteaProfile{}, err
	}
	if tokenBody.Error != "" || tokenBody.AccessToken == "" {
		return tickets.GiteaProfile{}, errors.New("gitea token exchange returned no access_token")
	}
	// Access token is used strictly for the two profile requests below and
	// immediately discarded when this function returns — never stored or logged.
	accessToken := tokenBody.AccessToken

	// 1. GET /user: immutable numeric ID, login, name, avatar_url (its .email may be unverified, so it is ignored).
	userReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/user", nil)
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	userReq.Header.Set("Authorization", "Bearer "+accessToken)
	userReq.Header.Set("Accept", "application/vnd.gitea+json")
	userReq.Header.Set("User-Agent", "m-factory")
	userResp, err := httpClient.Do(userReq)
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	defer userResp.Body.Close()
	if userResp.StatusCode != http.StatusOK {
		return tickets.GiteaProfile{}, fmt.Errorf("gitea /user status %d", userResp.StatusCode)
	}
	var giteaUser struct {
		ID        int64  `json:"id"`
		Login     string `json:"login"`
		Name      string `json:"full_name"`
		AvatarURL string `json:"avatar_url"`
	}
	if err := json.NewDecoder(io.LimitReader(userResp.Body, 128<<10)).Decode(&giteaUser); err != nil {
		return tickets.GiteaProfile{}, err
	}
	if giteaUser.ID <= 0 || strings.TrimSpace(giteaUser.Login) == "" {
		return tickets.GiteaProfile{}, errors.New("gitea /user missing id or login")
	}

	// 2. GET /user/emails: verified emails only, preferring the primary one.
	var verifiedEmails []string
	var primaryEmail string
	emailsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(apiBase, "/")+"/user/emails", nil)
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	emailsReq.Header.Set("Authorization", "Bearer "+accessToken)
	emailsReq.Header.Set("Accept", "application/vnd.gitea+json")
	emailsReq.Header.Set("User-Agent", "m-factory")
	emailsResp, err := httpClient.Do(emailsReq)
	if err != nil {
		return tickets.GiteaProfile{}, err
	}
	defer emailsResp.Body.Close()
	if emailsResp.StatusCode == http.StatusOK {
		var giteaEmails []struct {
			Email    string `json:"email"`
			Primary  bool   `json:"primary"`
			Verified bool   `json:"verified"`
		}
		if err := json.NewDecoder(io.LimitReader(emailsResp.Body, 256<<10)).Decode(&giteaEmails); err != nil {
			return tickets.GiteaProfile{}, err
		}
		for _, em := range giteaEmails {
			if !em.Verified {
				continue
			}
			addr := strings.ToLower(strings.TrimSpace(em.Email))
			if addr == "" {
				continue
			}
			verifiedEmails = append(verifiedEmails, addr)
			if em.Primary && primaryEmail == "" {
				primaryEmail = addr
			}
		}
	}

	return tickets.GiteaProfile{
		ID:             strconv.FormatInt(giteaUser.ID, 10),
		Login:          giteaUser.Login,
		Name:           giteaUser.Name,
		AvatarURL:      giteaUser.AvatarURL,
		PrimaryEmail:   primaryEmail,
		VerifiedEmails: verifiedEmails,
	}, nil
}
