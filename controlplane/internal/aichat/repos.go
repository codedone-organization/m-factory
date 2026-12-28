package aichat

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/forgeauth"
)

const (
	// syncEvery is how long a copy counts as fresh, so a conversation does not
	// fetch again for every message.
	syncEvery   = 5 * time.Minute
	syncTimeout = 2 * time.Minute
	syncWorkers = 4
)

// Repository is a repository to copy: where it lives and the token to read it
// with.
type Repository struct {
	Name   string // owner/name
	Kind   forge.Kind
	URL    string // the code host's base URL
	Token  string
	CAFile string
}

// sync brings the read-only copy of each repository's default branch up to
// date and returns the names of those that are there to read. A repository that
// cannot be copied is reported as a status event and left out; it does not stop
// the chat.
func (s *Service) sync(ctx context.Context, repositories []Repository, emit func(Event)) []string {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()
	if s.lastSynced == nil {
		s.lastSynced = map[string]time.Time{}
	}
	if err := os.MkdirAll(s.ReposDir, 0o700); err != nil {
		emit(Event{Type: "status", Text: "Repositories are not available: " + err.Error()})
		return nil
	}

	var stale []Repository
	for _, repository := range repositories {
		if time.Since(s.lastSynced[repository.Name]) >= syncEvery || !isCopy(s.path(repository.Name)) {
			stale = append(stale, repository)
		}
	}
	if len(stale) > 0 {
		emit(Event{Type: "status", Text: fmt.Sprintf("Updating %d repository copies…", len(stale))})
	}

	failures := make([]error, len(stale))
	var group sync.WaitGroup
	slots := make(chan struct{}, syncWorkers)
	for index, repository := range stale {
		group.Add(1)
		slots <- struct{}{}
		go func() {
			defer group.Done()
			defer func() { <-slots }()
			failures[index] = s.update(ctx, repository)
		}()
	}
	group.Wait()
	for index, repository := range stale {
		if failures[index] == nil {
			s.lastSynced[repository.Name] = time.Now()
			continue
		}
		emit(Event{Type: "status", Text: fmt.Sprintf("Could not copy %s: %v", repository.Name, failures[index])})
	}

	var available []string
	for _, repository := range repositories {
		if isCopy(s.path(repository.Name)) {
			available = append(available, repository.Name)
		}
	}
	return available
}

func (s *Service) path(name string) string {
	return filepath.Join(s.ReposDir, filepath.FromSlash(name))
}

func isCopy(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil && info.IsDir()
}

// update clones or fetches one repository, shallowly, on its default branch.
// The copy is left without write permission, so even an agent that ignores its
// instructions has to change permissions first.
func (s *Service) update(ctx context.Context, repository Repository) error {
	if !forge.ValidRepositoryName(repository.Name) {
		return fmt.Errorf("invalid repository name")
	}
	if repository.Token == "" {
		return fmt.Errorf("no %s token on the control plane", repository.Kind.TokenEnv())
	}
	ctx, cancel := context.WithTimeout(ctx, syncTimeout)
	defer cancel()

	path := s.path(repository.Name)
	environment, err := gitEnvironment(s.getenv(), repository)
	if err != nil {
		return err
	}
	var arguments [][]string
	if isCopy(path) {
		if err := setWritable(path, true); err != nil {
			return err
		}
		arguments = [][]string{
			{"fetch", "--depth", "1", "--no-tags", "origin", "HEAD"},
			{"reset", "--hard", "--quiet", "FETCH_HEAD"},
		}
	} else {
		if err := os.RemoveAll(path); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		url := strings.TrimRight(repository.URL, "/") + "/" + repository.Name + ".git"
		arguments = [][]string{{"clone", "--depth", "1", "--no-tags", "--quiet", url, path}}
	}
	var failure error
	for _, args := range arguments {
		args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)
		cmd := exec.CommandContext(ctx, "git", args...)
		if args[len(args)-1] != path {
			cmd.Dir = path
		}
		cmd.Env = environment
		if output, err := cmd.CombinedOutput(); err != nil {
			failure = fmt.Errorf("git %s: %s", args[4], lastLine(string(output), repository.Token))
			break
		}
	}
	if failure != nil {
		if isCopy(path) {
			_ = setWritable(path, false)
		}
		return failure
	}
	return setWritable(path, false)
}

func gitEnvironment(getenv func(string) string, repository Repository) ([]string, error) {
	credentials, err := forgeauth.Environment(repository.Kind, repository.Token, repository.URL, repository.Name)
	if err != nil {
		return nil, err
	}
	environment := []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	for _, name := range []string{"PATH", "HOME", "LANG", "TMPDIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR"} {
		if value := getenv(name); value != "" {
			environment = append(environment, name+"="+value)
		}
	}
	if repository.CAFile != "" {
		environment = append(environment, "GIT_SSL_CAINFO="+repository.CAFile)
	}
	return append(environment, credentials...), nil
}

// lastLine is the last non-empty line of git's output, without the token.
func lastLine(output, token string) string {
	output = strings.ReplaceAll(output, token, "***")
	lines := strings.Split(strings.TrimSpace(output), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 200 {
		line = line[:200]
	}
	return line
}

// setWritable turns the owner's write permission on or off for a whole copy.
func setWritable(root string, writable bool) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		mode := info.Mode().Perm()
		if writable {
			mode |= 0o200
		} else {
			mode &^= 0o222
		}
		if mode == info.Mode().Perm() {
			return nil
		}
		return os.Chmod(path, mode)
	})
}
