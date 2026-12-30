package fakeforge

import (
	"fmt"
	"net/http"
	"strings"
)

// OAuthUser is a Gitea account a person signs in to M-Factory with.
type OAuthUser struct {
	ID       int64
	Login    string
	FullName string
	Emails   []OAuthEmail
}

// OAuthEmail is one address of an OAuthUser, as GET /user/emails lists it.
type OAuthEmail struct {
	Email    string
	Primary  bool
	Verified bool
}

// oauthState is the fake Gitea's OAuth sign-in: codes not yet exchanged, and
// the access tokens issued for them. Its zero value is ready; g.mu guards it.
type oauthState struct {
	codes  map[string]OAuthUser
	tokens map[string]OAuthUser
	issued int
}

// AddOAuthCode registers a one-time authorization code for user, as if user
// had signed in on the fake Gitea and approved M-Factory. Only a Gitea fake
// answers OAuth; on a GitHub fake the code is never used.
func (g *Forge) AddOAuthCode(code string, user OAuthUser) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.oauth.codes == nil {
		g.oauth.codes = map[string]OAuthUser{}
	}
	g.oauth.codes[code] = user
}

// serveOAuth answers the Gitea OAuth sign-in and reports whether it did:
// POST /login/oauth/access_token exchanges a code once for an access token,
// and GET /api/v1/user and /api/v1/user/emails with that token as Bearer
// return its user. Every other request, including a Bearer token OAuth did
// not issue, is left to serve unchanged.
//
// The exchange does not check client_id, client_secret, redirect_uri or the
// PKCE code_verifier, and does not require grant_type, which the control
// plane does not send. OAuth requests skip the hook, Fail and Calls, so the
// calls tests expect from accounts stay the same.
func (g *Forge) serveOAuth(w http.ResponseWriter, r *http.Request) bool {
	if g.kind != Gitea {
		return false
	}
	if r.URL.Path == "/login/oauth/access_token" && r.Method == http.MethodPost {
		g.exchangeOAuthCode(w, r)
		return true
	}
	token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || r.Method != http.MethodGet || (r.URL.Path != "/api/v1/user" && r.URL.Path != "/api/v1/user/emails") {
		return false
	}
	g.mu.Lock()
	user, ok := g.oauth.tokens[token]
	g.mu.Unlock()
	if !ok {
		return false
	}
	if r.URL.Path == "/api/v1/user/emails" {
		emails := []map[string]any{}
		for _, email := range user.Emails {
			emails = append(emails, map[string]any{"email": email.Email, "primary": email.Primary, "verified": email.Verified})
		}
		writeJSON(w, http.StatusOK, emails)
		return true
	}
	primary := ""
	for _, email := range user.Emails {
		if email.Primary {
			primary = email.Email
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": user.ID, "login": user.Login, "full_name": user.FullName, "avatar_url": "", "email": primary})
	return true
}

// exchangeOAuthCode spends a registered code on an access token for its user.
// An unknown, spent or empty code is an invalid_grant, as Gitea answers.
func (g *Forge) exchangeOAuthCode(w http.ResponseWriter, r *http.Request) {
	code := ""
	if err := r.ParseForm(); err == nil {
		code = r.PostForm.Get("code")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	user, ok := g.oauth.codes[code]
	if code == "" || !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	delete(g.oauth.codes, code)
	if g.oauth.tokens == nil {
		g.oauth.tokens = map[string]OAuthUser{}
	}
	g.oauth.issued++
	token := fmt.Sprintf("gto_fake_oauth_%d", g.oauth.issued)
	g.oauth.tokens[token] = user
	writeJSON(w, http.StatusOK, map[string]string{"access_token": token, "token_type": "bearer"})
}
