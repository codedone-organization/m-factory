package steps

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/bdd/integrations"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// roles are the people's roles the scenarios name in Russian.
var roles = map[string]string{"администратор": "admin", "участник": "member", "наблюдатель": "viewer"}

// signInAs gives the scenario a browser session of a person with the role:
// invited with m-factory invite create, and signed in through Gitea OAuth on
// the fake Gitea, as a browser does.
func (w *world) signInAs(name string) {
	w.start()
	role := roles[name]
	login := "user-" + role
	invite := mustRun(w.t, w.sys.root, w.sys.cli, "m-factory", "--config", filepath.Join(w.sys.root, "config.yaml"), "invite", "create", "--gitea", login, "--role", role)
	secret, err := inviteSecret(invite)
	if err != nil {
		w.t.Fatal(err)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		w.t.Fatal(err)
	}
	browser := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	body, err := json.Marshal(map[string]string{"token": secret})
	if err != nil {
		w.t.Fatal(err)
	}
	prepared := integrations.Browse(w.t, w.sys.url, browser, http.MethodPost, "/api/v1/invites/prepare", body, http.StatusOK)
	_ = prepared.Body.Close()

	started := integrations.Browse(w.t, w.sys.url, browser, http.MethodGet, "/auth/gitea/start", nil, http.StatusFound)
	_ = started.Body.Close()
	location := started.Header.Get("Location")
	if !strings.HasPrefix(location, w.sys.fake.URL()+"/login/oauth/authorize") {
		w.t.Fatalf("/auth/gitea/start sends the browser to %q, want the fake Gitea's authorize page", location)
	}
	authorize, err := url.Parse(location)
	if err != nil {
		w.t.Fatal(err)
	}

	w.signIns++
	code := "bdd-code-" + role
	w.sys.fake.AddOAuthCode(code, fakeforge.OAuthUser{ID: int64(1000 + w.signIns), Login: login})
	callback := integrations.Browse(w.t, w.sys.url, browser, http.MethodGet, "/auth/gitea/callback?"+url.Values{"code": {code}, "state": {authorize.Query().Get("state")}}.Encode(), nil, http.StatusFound)
	_ = callback.Body.Close()

	base, err := url.Parse(w.sys.url)
	if err != nil {
		w.t.Fatal(err)
	}
	session := ""
	for _, cookie := range jar.Cookies(base) {
		if cookie.Name == "m_factory_session" {
			session = cookie.Value
		}
	}
	if session == "" {
		w.t.Fatalf("the Gitea sign-in of %s set no session cookie; it redirected to %q", login, callback.Header.Get("Location"))
	}
	w.cookie, w.bearer, w.anonymous = session, "", false
}

func inviteSecret(output string) (string, error) {
	line := strings.TrimSpace(output)
	index := strings.LastIndex(line, "#")
	if index < 0 || strings.TrimSpace(line[index+1:]) == "" {
		return "", errors.New("m-factory invite create printed no invite secret: " + output)
	}
	return strings.TrimSpace(line[index+1:]), nil
}

// useToken gives the scenario a new token from m-factory token create, with
// the flags that choose its role and scope.
func (w *world) useToken(name string, flags ...string) {
	w.start()
	args := append([]string{"--config", filepath.Join(w.sys.root, "config.yaml"), "token", "create", name}, flags...)
	token := firstLine(mustRun(w.t, w.sys.root, w.sys.cli, "m-factory", args...))
	if token == "" {
		w.t.Fatalf("m-factory token create %s printed no token", name)
	}
	w.bearer, w.cookie, w.anonymous = token, "", false
}

func TestInviteSecretIsAfterTheLastHash(t *testing.T) {
	for _, test := range []struct {
		output, want string
		fails        bool
	}{
		{"/#/invite#abc123\n", "abc123", false},
		{"https://m.example.test/#/invite#s3cr-et_\n", "s3cr-et_", false},
		{"/#/invite#\n", "", true},
		{"no secret here\n", "", true},
	} {
		got, err := inviteSecret(test.output)
		if got != test.want || (err != nil) != test.fails {
			t.Errorf("inviteSecret(%q) = %q, %v; want %q, error %v", test.output, got, err, test.want, test.fails)
		}
	}
}

func TestListenURLIsTheControlPlanesAddress(t *testing.T) {
	for _, test := range []struct {
		log, want string
		found     bool
	}{
		{"2026-12-29T12:00:00Z m-factory: control plane listening on http://127.0.0.1:53124\n", "http://127.0.0.1:53124", true},
		{"m-factory: control plane listening on https://127.0.0.1:443\nm-factory: hint: x\n", "https://127.0.0.1:443", true},
		{"m-factory: loading factory\n", "", false},
		{"", "", false},
	} {
		got, found := listenURL(test.log)
		if got != test.want || found != test.found {
			t.Errorf("listenURL(%q) = %q, %v; want %q, %v", test.log, got, found, test.want, test.found)
		}
	}
}

func TestStateReachedWaitsOnlyWhileTheJobCanStillMove(t *testing.T) {
	for _, test := range []struct {
		state, want string
		reached     bool
		ended       bool
	}{
		{"done", "done", true, false},
		{"working", "done", false, false},
		{"pr_ready", "done", false, false},
		{"waiting", "cancelled", false, false},
		{"failed", "done", false, true},
		{"cancelled", "done", false, true},
		{"done", "failed", false, true},
		{"failed", "failed", true, false},
	} {
		reached, err := stateReached(test.state, test.want)
		if reached != test.reached || (err != nil) != test.ended {
			t.Errorf("stateReached(%s, %s) = %v, %v", test.state, test.want, reached, err)
		}
	}
}
