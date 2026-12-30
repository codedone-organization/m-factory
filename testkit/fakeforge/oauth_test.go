package fakeforge_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

var alice = fakeforge.OAuthUser{
	ID:       42,
	Login:    "alice",
	FullName: "Alice Example",
	Emails: []fakeforge.OAuthEmail{
		{Email: "old@example.test", Verified: false},
		{Email: "alice@example.test", Primary: true, Verified: true},
	},
}

// exchange posts code to the fake's token endpoint the way the control plane
// does: a form without grant_type.
func exchange(t *testing.T, forge *fakeforge.Forge, code string) (int, map[string]string) {
	t.Helper()
	form := url.Values{"code": {code}, "client_id": {"m-factory"}, "client_secret": {"secret"}, "redirect_uri": {"http://localhost/callback"}, "code_verifier": {"verifier"}}
	response, err := http.PostForm(forge.URL()+"/login/oauth/access_token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var body map[string]string
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("token response is not a JSON object: %v", err)
	}
	return response.StatusCode, body
}

// get reads path from the fake with the Authorization header set to
// authorization, and decodes the JSON answer into answer when it is non-nil.
func get(t *testing.T, forge *fakeforge.Forge, path, authorization string, answer any) int {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, forge.URL()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if answer != nil {
		if err := json.NewDecoder(response.Body).Decode(answer); err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
	}
	return response.StatusCode
}

func TestOAuthCodeExchangeGivesTheProfile(t *testing.T) {
	t.Parallel()
	forge := fakeforge.Start(t, "m-factory", "account-token")
	forge.AddOAuthCode("code-1", alice)

	status, body := exchange(t, forge, "code-1")
	if status != http.StatusOK || body["access_token"] == "" || body["token_type"] != "bearer" {
		t.Fatalf("exchange = %d %v, want 200 with a bearer access_token", status, body)
	}
	bearer := "Bearer " + body["access_token"]

	var user map[string]any
	if status := get(t, forge, "/api/v1/user", bearer, &user); status != http.StatusOK {
		t.Fatalf("GET /api/v1/user = %d, want 200", status)
	}
	want := map[string]any{"id": float64(42), "login": "alice", "full_name": "Alice Example", "avatar_url": "", "email": "alice@example.test"}
	for key, value := range want {
		if user[key] != value {
			t.Errorf("user[%q] = %v, want %v", key, user[key], value)
		}
	}

	var emails []map[string]any
	if status := get(t, forge, "/api/v1/user/emails", bearer, &emails); status != http.StatusOK {
		t.Fatalf("GET /api/v1/user/emails = %d, want 200", status)
	}
	if len(emails) != 2 ||
		emails[0]["email"] != "old@example.test" || emails[0]["primary"] != false || emails[0]["verified"] != false ||
		emails[1]["email"] != "alice@example.test" || emails[1]["primary"] != true || emails[1]["verified"] != true {
		t.Fatalf("emails = %v, want both addresses with their flags", emails)
	}
	if calls := forge.Calls(); len(calls) != 0 {
		t.Errorf("Calls() = %v, want OAuth requests left out", calls)
	}
}

func TestOAuthUserWithoutEmailsListsNone(t *testing.T) {
	t.Parallel()
	forge := fakeforge.Start(t, "m-factory", "account-token")
	forge.AddOAuthCode("code-1", fakeforge.OAuthUser{ID: 7, Login: "bob"})
	_, body := exchange(t, forge, "code-1")

	var emails []map[string]any
	if status := get(t, forge, "/api/v1/user/emails", "Bearer "+body["access_token"], &emails); status != http.StatusOK || emails == nil || len(emails) != 0 {
		t.Fatalf("emails = %d %v, want 200 with an empty list", status, emails)
	}
}

func TestOAuthCodeIsInvalidUnlessRegisteredAndUnspent(t *testing.T) {
	t.Parallel()
	forge := fakeforge.Start(t, "m-factory", "account-token")
	forge.AddOAuthCode("code-1", alice)
	if status, _ := exchange(t, forge, "code-1"); status != http.StatusOK {
		t.Fatalf("first exchange = %d, want 200", status)
	}

	for name, code := range map[string]string{"spent": "code-1", "unknown": "code-2", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			status, body := exchange(t, forge, code)
			if status != http.StatusBadRequest || body["error"] != "invalid_grant" {
				t.Fatalf("exchange(%q) = %d %v, want 400 invalid_grant", code, status, body)
			}
		})
	}
}

func TestOAuthLeavesAccountTokensAsTheyWere(t *testing.T) {
	t.Parallel()
	forge := fakeforge.Start(t, "m-factory", "account-token")
	forge.AddOAuthCode("code-1", alice)
	if status, _ := exchange(t, forge, "code-1"); status != http.StatusOK {
		t.Fatalf("exchange = %d, want 200", status)
	}

	t.Run("unknown bearer token", func(t *testing.T) {
		var answer map[string]any
		if status := get(t, forge, "/api/v1/user", "Bearer not-issued", &answer); status != http.StatusUnauthorized {
			t.Fatalf("GET /api/v1/user = %d %v, want 401", status, answer)
		}
	})
	t.Run("account token on /user", func(t *testing.T) {
		var user map[string]any
		if status := get(t, forge, "/api/v1/user", "token account-token", &user); status != http.StatusOK {
			t.Fatalf("GET /api/v1/user = %d, want 200", status)
		}
		if user["id"] != float64(len("m-factory")) || user["login"] != "m-factory" || user["email"] != "m-factory@example.test" {
			t.Fatalf("user = %v, want the account's old answer", user)
		}
	})
	t.Run("account token on /user/emails", func(t *testing.T) {
		var answer map[string]any
		if status := get(t, forge, "/api/v1/user/emails", "token account-token", &answer); status != http.StatusNotFound || !strings.Contains(answer["message"].(string), "unknown call") {
			t.Fatalf("GET /api/v1/user/emails = %d %v, want 404 unknown call", status, answer)
		}
	})
}

func TestGitHubFakeHasNoOAuth(t *testing.T) {
	t.Parallel()
	forge := fakeforge.StartGitHub(t, "m-factory", "account-token")
	forge.AddOAuthCode("code-1", alice)

	response, err := http.PostForm(forge.URL()+"/login/oauth/access_token", url.Values{"code": {"code-1"}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("POST /login/oauth/access_token = %d, want 404", response.StatusCode)
	}
}
