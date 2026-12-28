package aichat

import "strings"

// passthrough are the control plane's variables the agent keeps: where to
// find programs, the user's home (for the agent's own login), proxies and
// certificates, and the credentials of the agent's model provider.
//
// The code host tokens (GITEA_TOKEN, GITHUB_TOKEN) are deliberately not here:
// they can merge into protected branches, and the agent has no need of them.
var passthrough = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "TERM", "TMPDIR",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME",
	"CODEX_HOME", "OPENAI_API_KEY", "OPENAI_BASE_URL", "OPENAI_ORG_ID",
	"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL",
}

// processEnvironment builds the agent's environment from the allowlist only.
func processEnvironment(getenv func(string) string, dir string) []string {
	environment := make([]string, 0, len(passthrough)+1)
	for _, name := range passthrough {
		if value := getenv(name); value != "" && !strings.ContainsAny(value, "\x00") {
			environment = append(environment, name+"="+value)
		}
	}
	return append(environment, "PWD="+dir)
}
