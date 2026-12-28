package forge

import (
	"fmt"
	"net/url"
	"strings"
)

// Kind is a code host's kind.
type Kind string

const (
	Gitea  Kind = "gitea"
	GitHub Kind = "github"
)

// DefaultKind is the kind a job, project or setting that names none means:
// Gitea, which every job before GitHub support worked on.
const DefaultKind = Gitea

// Kinds are every code host M-Factory works with, in the order pages list
// them.
var Kinds = []Kind{Gitea, GitHub}

// DefaultGitHubURL is github.url when it is not set.
const DefaultGitHubURL = "https://github.com"

// dialect is everything M-Factory knows about one kind of code host: how to
// reach its API, and how messages and settings pages describe it. gitea.go
// and github.go each define one; nothing outside this package needs to know
// which kind it talks to.
type dialect struct {
	name string
	// tokenEnv holds a token for the kind, on the control plane and on
	// runners alike.
	tokenEnv string
	// gitUser is the user name Git sends with a token over HTTPS.
	gitUser string
	// pullPath is the pull request segment of a pull request's web address.
	pullPath string
	// defaultURL is the host's address when its section names none, or "".
	defaultURL string
	open       func(base *url.URL, token string, options []Option) Host
	// mergerCannotMerge says what lets the control plane's account merge
	// into a protected branch it may not merge into yet.
	mergerCannotMerge func(branch, login string) string
	// runnerProblem says why a runner's account could get around M-Factory
	// on a protected branch, or "".
	runnerProblem func(access Access, branch, login string) string
	// protectAdvice says how to protect every default branch so the runner
	// account cannot change it, for the setup page.
	protectAdvice func(runnerHandle string) string
	// adminWarning says why the merging account should not be an admin.
	adminWarning func(login string) string
}

var dialects = map[Kind]*dialect{Gitea: &giteaDialect, GitHub: &githubDialect}

// dialect is the kind's dialect, or the default kind's for an unknown kind,
// so an error with no kind still reads well.
func (k Kind) dialect() *dialect {
	if d, ok := dialects[k]; ok {
		return d
	}
	return dialects[DefaultKind]
}

// ParseKind reads a code host's kind. Empty means DefaultKind.
func ParseKind(value string) (Kind, error) {
	kind := Kind(strings.ToLower(strings.TrimSpace(value)))
	if kind == "" {
		return DefaultKind, nil
	}
	if kind.Valid() {
		return kind, nil
	}
	return "", fmt.Errorf("unknown code host %q (expected gitea or github)", value)
}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	_, ok := dialects[k]
	return ok
}

// Name is how messages name the kind.
func (k Kind) Name() string { return k.dialect().name }

// TokenEnv is the variable that holds a token for the kind, on the control
// plane and on runners alike.
func (k Kind) TokenEnv() string { return k.dialect().tokenEnv }

// GitUser is the user name Git sends with the kind's token over HTTPS.
func (k Kind) GitUser() string { return k.dialect().gitUser }

// DefaultURL is the address of the kind's host when config names none, or ""
// when the kind has no public instance.
func (k Kind) DefaultURL() string { return k.dialect().defaultURL }

// ProtectionAdvice says how to protect each default branch on the kind's
// host, so that the runner account (runnerHandle) can change none of them.
func (k Kind) ProtectionAdvice(runnerHandle string) string {
	return k.dialect().protectAdvice(runnerHandle)
}

// AdminWarning says why login, the merging account, should not be an admin
// of a repository on the kind's host, and what to give it instead.
func (k Kind) AdminWarning(login string) string { return k.dialect().adminWarning(login) }

// PRURL is the web address of a pull request on the code host of kind at
// baseURL.
func PRURL(kind Kind, baseURL, repository string, number int) string {
	return fmt.Sprintf("%s/%s/%s/%d", strings.TrimRight(baseURL, "/"), repository, kind.dialect().pullPath, number)
}

// MergerProblem says why login, the control plane's account, cannot be the
// only way into access's branch, or "" when it can: the branch must be
// protected and login must be allowed to merge into it.
func MergerProblem(access Access, login string) string {
	branch := access.branchName()
	switch {
	case !access.Protected:
		return unprotected(branch)
	case !access.CanMerge:
		return access.Forge.dialect().mergerCannotMerge(branch, login)
	}
	return ""
}

// RunnerProblem says why login, a runner's account, could get around
// M-Factory on access's branch, or "" when it cannot: the branch must be
// protected and login must be able neither to push to it nor to merge into
// it. Where an admin can change the protection itself, it must not be an
// admin either.
func RunnerProblem(access Access, login string) string {
	return access.Forge.dialect().runnerProblem(access, access.branchName(), login)
}

func unprotected(branch string) string {
	return fmt.Sprintf("branch %s is not protected, so an agent could push to it", branch)
}
