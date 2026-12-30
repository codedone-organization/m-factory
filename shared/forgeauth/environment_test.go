package forgeauth

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

func parseEnv(t *testing.T, env []string) map[string]string {
	t.Helper()
	parsed := make(map[string]string, len(env))
	for _, entry := range env {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", entry)
		}
		if _, exists := parsed[key]; exists {
			t.Fatalf("duplicate env key %q", key)
		}
		parsed[key] = value
	}
	return parsed
}

func gitConfig(t *testing.T, parsed map[string]string) [][2]string {
	t.Helper()
	count, err := strconv.Atoi(parsed["GIT_CONFIG_COUNT"])
	if err != nil {
		t.Fatalf("GIT_CONFIG_COUNT: %v", err)
	}
	pairs := make([][2]string, count)
	for i := range count {
		pairs[i] = [2]string{parsed["GIT_CONFIG_KEY_"+strconv.Itoa(i)], parsed["GIT_CONFIG_VALUE_"+strconv.Itoa(i)]}
	}
	return pairs
}

func TestEnvironment(t *testing.T) {
	const token = "0123456789abcdef"
	env, err := Environment(forge.Gitea, token, "https://gitea.example.com:8443/", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseEnv(t, env)
	for key, want := range map[string]string{
		"GITEA_TOKEN":                token,
		"M_FACTORY_FORGE":            "gitea",
		"M_FACTORY_FORGE_URL":        "https://gitea.example.com:8443",
		"M_FACTORY_REPOSITORY":       "owner/repo",
		"M_FACTORY_FORGE_HOST":       "gitea.example.com:8443",
		"M_FACTORY_GITEA_URL":        "https://gitea.example.com:8443",
		"M_FACTORY_GITEA_REPOSITORY": "owner/repo",
		"M_FACTORY_GITEA_PROTOCOL":   "https",
		"M_FACTORY_GITEA_HOST":       "gitea.example.com:8443",
		"M_FACTORY_GITEA_PATH":       "owner/repo",
		"GIT_TERMINAL_PROMPT":        "0",
		"GIT_ASKPASS":                "",
		"SSH_ASKPASS":                "",
	} {
		if parsed[key] != want {
			t.Errorf("%s = %q, want %q", key, parsed[key], want)
		}
	}
	pairs := gitConfig(t, parsed)
	want := [][2]string{
		{"credential.helper", ""},
		{"credential.helper", helperFor(forge.Gitea)},
		{"credential.https://gitea.example.com:8443.helper", ""},
		{"credential.https://gitea.example.com:8443.helper", helperFor(forge.Gitea)},
		{"credential.useHttpPath", "true"},
		{"http.extraHeader", ""},
		{"http.https://gitea.example.com:8443/.extraHeader", ""},
		{"url.https://gitea.example.com:8443/.insteadOf", "git@gitea.example.com:"},
		{"url.https://gitea.example.com:8443/.insteadOf", "ssh://git@gitea.example.com/"},
	}
	if !slices.Equal(pairs, want) {
		t.Fatalf("git config =\n%#v\nwant\n%#v", pairs, want)
	}
	for _, pair := range pairs {
		if strings.Contains(pair[0]+pair[1], token) {
			t.Fatalf("git config leaks the token: %v", pair)
		}
	}
}

func TestEnvironmentWithASubpath(t *testing.T) {
	env, err := Environment(forge.Gitea, "t", "https://example.com/gitea", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	if got := parseEnv(t, env)["M_FACTORY_GITEA_PATH"]; got != "gitea/owner/repo" {
		t.Fatalf("M_FACTORY_GITEA_PATH = %q", got)
	}
}

func TestEnvironmentRejects(t *testing.T) {
	cases := []struct{ token, url, repository string }{
		{"", "https://gitea.test", "owner/repo"},
		{"a\nb", "https://gitea.test", "owner/repo"},
		{"a\rb", "https://gitea.test", "owner/repo"},
		{"a\x00b", "https://gitea.test", "owner/repo"},
		{"t", "gitea.test", "owner/repo"},
		{"t", "https://gitea.test", "owner"},
		{"t", "https://gitea.test", "owner/../x"},
		{"t", "https://gitea.test", "owner/repo/extra"},
	}
	for _, c := range cases {
		if env, err := Environment(forge.Gitea, c.token, c.url, c.repository); err == nil || env != nil {
			t.Errorf("Environment(forge.Gitea, %q, %q, %q) = %v, %v", c.token, c.url, c.repository, env, err)
		}
	}
}

func runHelper(t *testing.T, env []string, action, stdin string) (string, error) {
	return runKindHelper(t, forge.Gitea, env, action, stdin)
}

func runKindHelper(t *testing.T, kind forge.Kind, env []string, action, stdin string) (string, error) {
	t.Helper()
	// Git runs "!..." helpers as sh -c '<cmd> "$@"' - <action>.
	command := exec.Command("sh", "-c", strings.TrimPrefix(helperFor(kind), "!")+` "$@"`, "-", action)
	command.Dir = t.TempDir()
	command.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	command.Stdin = strings.NewReader(stdin)
	var stdout bytes.Buffer
	command.Stdout = &stdout
	err := command.Run()
	return stdout.String(), err
}

func TestHelperScoping(t *testing.T) {
	// Shell and printf metacharacters check quoting and %s formatting.
	const token = `tok%s$HOME'"\=123`
	env, err := Environment(forge.Gitea, token, "https://gitea.example.com:8443", "owner/repo")
	if err != nil {
		t.Fatal(err)
	}
	want := "username=m-factory\npassword=" + token + "\n"
	for name, stdin := range map[string]string{
		"exact path":   "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo\n\n",
		".git suffix":  "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo.git\n\n",
		"other fields": "username=x\nprotocol=https\nfoo=bar\nhost=gitea.example.com:8443\npath=owner/repo\n\n",
	} {
		out, err := runHelper(t, env, "get", stdin)
		if err != nil || out != want {
			t.Errorf("allows %s: out = %q, err = %v", name, out, err)
		}
	}
	for name, stdin := range map[string]string{
		"http":             "protocol=http\nhost=gitea.example.com:8443\npath=owner/repo\n\n",
		"no protocol":      "host=gitea.example.com:8443\npath=owner/repo\n\n",
		"no port":          "protocol=https\nhost=gitea.example.com\npath=owner/repo\n\n",
		"other host":       "protocol=https\nhost=evil.example\npath=owner/repo\n\n",
		"suffix spoof":     "protocol=https\nhost=gitea.example.com:8443.evil\npath=owner/repo\n\n",
		"other repository": "protocol=https\nhost=gitea.example.com:8443\npath=owner/other\n\n",
		"other owner":      "protocol=https\nhost=gitea.example.com:8443\npath=evil/repo\n\n",
		"prefix":           "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo-extra\n\n",
		"subpath":          "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo/info/refs\n\n",
		"double .git":      "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo.git.git\n\n",
		"case":             "protocol=https\nhost=gitea.example.com:8443\npath=OWNER/REPO\n\n",
		"no path":          "protocol=https\nhost=gitea.example.com:8443\n\n",
		"empty":            "",
	} {
		if out, err := runHelper(t, env, "get", stdin); err == nil || out != "" {
			t.Errorf("denies %s: out = %q, err = %v", name, out, err)
		}
	}
	for _, action := range []string{"store", "erase"} {
		if out, err := runHelper(t, env, action, "protocol=https\nhost=gitea.example.com:8443\npath=owner/repo\n\n"); err != nil || out != "" {
			t.Errorf("%s: out = %q, err = %v", action, out, err)
		}
	}
}

func TestGitClonesThroughTheHelper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	if output, err := exec.Command("git", "init", "--bare", "--initial-branch=main", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	fake.SetRemote(bare)
	fake.RequireGitAuth()
	env, err := Environment(forge.Gitea, "bot-token", fake.URL(), fakeforge.Repository)
	if err != nil {
		t.Fatal(err)
	}
	clone := exec.Command("git", "clone", fake.URL()+"/"+fakeforge.Repository+".git", filepath.Join(root, "work"))
	clone.Env = append(os.Environ(), env...)
	clone.Env = append(clone.Env, "HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir())
	if output, err := clone.CombinedOutput(); err != nil {
		t.Fatalf("clone through the helper: %v\n%s", err, output)
	}
	other, _ := Environment(forge.Gitea, "bot-token", fake.URL(), "owner/other")
	clone = exec.Command("git", "clone", fake.URL()+"/"+fakeforge.Repository+".git", filepath.Join(root, "work2"))
	clone.Env = append(append(os.Environ(), other...), "HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir())
	if output, err := clone.CombinedOutput(); err == nil {
		t.Fatalf("a helper for another repository answered: %s", output)
	}
}

func TestGitHubEnvironment(t *testing.T) {
	const token = "ghp_0123456789"
	env, err := Environment(forge.GitHub, token, "https://github.com", "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	parsed := parseEnv(t, env)
	for key, want := range map[string]string{
		"GITHUB_TOKEN":             token,
		"M_FACTORY_FORGE":          "github",
		"M_FACTORY_FORGE_URL":      "https://github.com",
		"M_FACTORY_REPOSITORY":     "acme/app",
		"M_FACTORY_FORGE_PROTOCOL": "https",
		"M_FACTORY_FORGE_HOST":     "github.com",
		"M_FACTORY_FORGE_PATH":     "acme/app",
	} {
		if parsed[key] != want {
			t.Errorf("%s = %q, want %q", key, parsed[key], want)
		}
	}
	for key := range parsed {
		if strings.HasPrefix(key, "M_FACTORY_GITEA_") || key == "GITEA_TOKEN" {
			t.Errorf("a GitHub step gets %s", key)
		}
	}
	out, err := runKindHelper(t, forge.GitHub, env, "get", "protocol=https\nhost=github.com\npath=acme/app.git\n\n")
	if err != nil || out != "username=x-access-token\npassword="+token+"\n" {
		t.Fatalf("helper = %q, %v", out, err)
	}
	if out, err := runKindHelper(t, forge.GitHub, env, "get", "protocol=https\nhost=github.com\npath=acme/other\n\n"); err == nil || out != "" {
		t.Fatalf("helper answered for another repository: %q", out)
	}
	if _, err := Environment("gitlab", token, "https://gitlab.com", "acme/app"); err == nil {
		t.Fatal("an unknown code host was accepted")
	}
}

func TestGitClonesFromGitHubThroughTheHelper(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	if output, err := exec.Command("git", "init", "--bare", "--initial-branch=main", bare).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	fake.SetRemote(bare)
	fake.RequireGitAuth()
	env, err := Environment(forge.GitHub, "bot-token", fake.URL(), fakeforge.Repository)
	if err != nil {
		t.Fatal(err)
	}
	clone := exec.Command("git", "clone", fake.URL()+"/"+fakeforge.Repository+".git", filepath.Join(root, "work"))
	clone.Env = append(append(os.Environ(), env...), "HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir(), "GITEA_TOKEN=")
	if output, err := clone.CombinedOutput(); err != nil {
		t.Fatalf("clone through the helper: %v\n%s", err, output)
	}
}
