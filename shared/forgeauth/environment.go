// Package forgeauth gives a step process the code host credentials for one
// repository and nothing broader.
package forgeauth

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/codedone-organization/m-factory/shared/forge"
)

// helperFor answers Git's credential requests only for the configured
// protocol, host and repository path, from the process's token variable
// (GITEA_TOKEN or GITHUB_TOKEN), as the kind's Git user. Git sends host with
// its port, and path without a leading slash.
func helperFor(kind forge.Kind) string {
	return `!f() { test "$1" = get || exit 0; protocol= host= path=; while IFS= read -r line; do case "$line" in protocol=*) protocol=${line#protocol=} ;; host=*) host=${line#host=} ;; path=*) path=${line#path=} ;; esac; done; test -n "$protocol" && test "$protocol" = "$M_FACTORY_FORGE_PROTOCOL" && test "$host" = "$M_FACTORY_FORGE_HOST" && { test "$path" = "$M_FACTORY_FORGE_PATH" || test "$path" = "$M_FACTORY_FORGE_PATH.git"; } || exit 1; printf 'username=` + kind.GitUser() + `\npassword=%s\n' "$` + kind.TokenEnv() + `"; }; f`
}

// Environment supplies process-scoped credentials for repository on the code
// host of kind at baseURL. No credential is written to Git configuration,
// command arguments or remote URLs: a credential helper reads the token from
// the environment, and answers only for this repository.
//
// Every step sees M_FACTORY_FORGE, M_FACTORY_FORGE_URL, M_FACTORY_REPOSITORY
// and the token under its own name, GITEA_TOKEN or GITHUB_TOKEN. A Gitea
// repository also gets the M_FACTORY_GITEA_* variables that steps written
// before GitHub support read.
func Environment(kind forge.Kind, token, baseURL, repository string) ([]string, error) {
	if !kind.Valid() {
		return nil, fmt.Errorf("unknown code host %q", kind)
	}
	if token == "" || strings.ContainsAny(token, "\r\n\x00") {
		return nil, fmt.Errorf("a %s token on one line is required", kind.Name())
	}
	if !forge.ValidRepositoryName(repository) {
		return nil, fmt.Errorf("invalid repository %q (expected owner/name)", repository)
	}
	base, err := forge.ParseURL(baseURL)
	if err != nil {
		return nil, err
	}
	root := base.String()
	path := strings.TrimPrefix(base.Path+"/"+repository, "/")
	helper := helperFor(kind)
	settings := [][2]string{
		// A reset entry stops Git falling back to broader credentials from
		// the user's own configuration.
		{"credential.helper", ""}, {"credential.helper", helper},
		{"credential." + root + ".helper", ""}, {"credential." + root + ".helper", helper},
		{"credential.useHttpPath", "true"},
		{"http.extraHeader", ""}, {"http." + root + "/.extraHeader", ""},
		{"url." + root + "/.insteadOf", "git@" + base.Hostname() + ":"},
		{"url." + root + "/.insteadOf", "ssh://git@" + base.Hostname() + "/"},
	}
	env := []string{
		kind.TokenEnv() + "=" + token,
		"M_FACTORY_FORGE=" + string(kind),
		"M_FACTORY_FORGE_URL=" + root,
		"M_FACTORY_REPOSITORY=" + repository,
		"M_FACTORY_FORGE_PROTOCOL=" + base.Scheme,
		"M_FACTORY_FORGE_HOST=" + base.Host,
		"M_FACTORY_FORGE_PATH=" + path,
	}
	if kind == forge.Gitea {
		env = append(env,
			"M_FACTORY_GITEA_URL="+root,
			"M_FACTORY_GITEA_REPOSITORY="+repository,
			"M_FACTORY_GITEA_PROTOCOL="+base.Scheme,
			"M_FACTORY_GITEA_HOST="+base.Host,
			"M_FACTORY_GITEA_PATH="+path,
		)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=", "SSH_ASKPASS=", "GIT_CONFIG_COUNT="+strconv.Itoa(len(settings)))
	for i, pair := range settings {
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, pair[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, pair[1]))
	}
	return env, nil
}
