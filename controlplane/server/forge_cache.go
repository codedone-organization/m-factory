package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

// forgeCacheTTL is how long code host lookups for /api/v1/setup and the
// settings pages are reused before asking the host again.
const (
	forgeCacheTTL             = 30 * time.Second
	maxConcurrentForgeLookups = 4
)

type cachedUser struct {
	value   forge.User
	expires time.Time
}

type cachedAccess struct {
	value   forge.Access
	expires time.Time
}

// forgeLookupCache holds short-lived code host lookup results for the setup
// and settings endpoints, by code host. Only successful answers are cached,
// so fixing a token or a branch protection rule shows up at once.
type forgeLookupCache struct {
	mu     sync.Mutex
	gen    uint64
	users  map[forge.Kind]cachedUser
	access map[string]cachedAccess
}

func repoCacheKey(kind forge.Kind, repository string) string {
	return string(kind) + ":" + strings.ToLower(repository)
}

func (c *forgeLookupCache) getUser(kind forge.Kind, now time.Time) (forge.User, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.users[kind]; ok && now.Before(entry.expires) {
		return entry.value, true, c.gen
	}
	return forge.User{}, false, c.gen
}

func (c *forgeLookupCache) setUser(kind forge.Kind, value forge.User, expires time.Time, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	if c.users == nil {
		c.users = map[forge.Kind]cachedUser{}
	}
	c.users[kind] = cachedUser{value: value, expires: expires}
}

func (c *forgeLookupCache) deleteUser(kind forge.Kind) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.users, kind)
}

func (c *forgeLookupCache) getAccess(kind forge.Kind, repository string, now time.Time) (forge.Access, bool, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if entry, ok := c.access[repoCacheKey(kind, repository)]; ok && now.Before(entry.expires) {
		return entry.value, true, c.gen
	}
	return forge.Access{}, false, c.gen
}

func (c *forgeLookupCache) setAccess(kind forge.Kind, repository string, value forge.Access, expires time.Time, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen != gen {
		return
	}
	if c.access == nil {
		c.access = map[string]cachedAccess{}
	}
	c.access[repoCacheKey(kind, repository)] = cachedAccess{value: value, expires: expires}
}

func (c *forgeLookupCache) deleteAccess(kind forge.Kind, repository string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.access, repoCacheKey(kind, repository))
}

func (c *forgeLookupCache) generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// invalidateRepo forgets what M-Factory learned about one repository, on
// every code host.
func (c *forgeLookupCache) invalidateRepo(repository string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	for _, kind := range forge.Kinds {
		delete(c.access, repoCacheKey(kind, repository))
	}
}

// clear forgets every lookup, such as after a reload.
func (c *forgeLookupCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.gen++
	c.users = nil
	c.access = nil
}

func refreshRequested(r *http.Request) bool {
	if r == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh"))) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func (s *Server) currentTime() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now()
}

func (s *Server) acquireForgeSlot(ctx context.Context) (func(), error) {
	if s.forgeSem == nil {
		return func() {}, nil
	}
	select {
	case s.forgeSem <- struct{}{}:
		return func() { <-s.forgeSem }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// client is the control plane's client for a code host: the merging
// account's token for that host.
func (s *Server) client(kind forge.Kind) (forge.Host, error) {
	if client := s.clients[kind]; client != nil {
		return client, nil
	}
	return nil, fmt.Errorf("%s is not set up in config.yaml; add its %s: section", kind.Name(), kind)
}

// mergerAccount is the account the control plane's token for a code host
// (GITEA_TOKEN or GITHUB_TOKEN) belongs to.
func (s *Server) mergerAccount(ctx context.Context, kind forge.Kind, refresh bool) (forge.User, error) {
	var gen uint64
	if !refresh {
		user, ok, g := s.forgeCache.getUser(kind, s.currentTime())
		if ok {
			return user, nil
		}
		gen = g
	} else {
		gen = s.forgeCache.generation()
	}
	client, err := s.client(kind)
	if err != nil {
		return forge.User{}, err
	}
	release, err := s.acquireForgeSlot(ctx)
	if err != nil {
		return forge.User{}, err
	}
	defer release()
	user, err := client.CurrentUser(ctx)
	if err != nil {
		s.forgeCache.deleteUser(kind)
		return forge.User{}, err
	}
	s.forgeCache.setUser(kind, user, s.currentTime().Add(forgeCacheTTL), gen)
	return user, nil
}

// repoAccess is what the control plane's account may do on a repository and
// its default branch.
func (s *Server) repoAccess(ctx context.Context, kind forge.Kind, repository string, refresh bool) (forge.Access, error) {
	var gen uint64
	if !refresh {
		access, ok, g := s.forgeCache.getAccess(kind, repository, s.currentTime())
		if ok {
			return access, nil
		}
		gen = g
	} else {
		gen = s.forgeCache.generation()
	}
	client, err := s.client(kind)
	if err != nil {
		return forge.Access{}, err
	}
	release, err := s.acquireForgeSlot(ctx)
	if err != nil {
		return forge.Access{}, err
	}
	defer release()
	access, err := client.RepositoryAccess(ctx, repository)
	if err != nil {
		s.forgeCache.deleteAccess(kind, repository)
		return forge.Access{}, err
	}
	s.forgeCache.setAccess(kind, repository, access, s.currentTime().Add(forgeCacheTTL), gen)
	return access, nil
}

// accessProblem says why the control plane cannot be the only way into a
// repository's default branch, or "" when it can.
func accessProblem(access forge.Access, login string) string {
	return forge.MergerProblem(access, login)
}

// singleAccountWarning is a branch protection problem on a host in
// single_account mode, where M-Factory does not require the boundary: it is
// shown, but no longer blocks the repository.
func singleAccountWarning(problem string) string {
	return "single_account is on, so this is allowed: " + problem + ". An agent can change this branch without the merge gate."
}
