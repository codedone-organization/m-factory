package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

func TestClientIPTrustedProxyHops(t *testing.T) {
	if got := clientIP(nil, 1); got != "" {
		t.Fatalf("clientIP(nil) = %q, want empty", got)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = "10.0.0.5:4321"
	req.Header.Add("X-Forwarded-For", "198.51.100.1, invalid-ip")
	req.Header.Add("X-Forwarded-For", "203.0.113.9, 2001:db8::1")

	// 0 trusted hops ignores X-Forwarded-For.
	if got := clientIP(req, 0); got != "10.0.0.5" {
		t.Fatalf("hops=0 got %q, want 10.0.0.5", got)
	}
	// 1 hop selects rightmost valid IP.
	if got := clientIP(req, 1); got != "2001:db8::1" {
		t.Fatalf("hops=1 got %q, want 2001:db8::1", got)
	}
	// 2 hops selects second from right across combined headers.
	if got := clientIP(req, 2); got != "203.0.113.9" {
		t.Fatalf("hops=2 got %q, want 203.0.113.9", got)
	}
	// More hops than IPs falls back to leftmost valid IP.
	if got := clientIP(req, 5); got != "198.51.100.1" {
		t.Fatalf("hops=5 got %q, want 198.51.100.1", got)
	}

	// Plain RemoteAddr without port falls back cleanly.
	bare := httptest.NewRequest(http.MethodGet, "/", nil)
	bare.RemoteAddr = "192.0.2.44"
	if got := clientIP(bare, 1); got != "192.0.2.44" {
		t.Fatalf("bare RemoteAddr got %q, want 192.0.2.44", got)
	}
}

func TestIPRateLimiterBurstRefillAndLRUEviction(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	limiter := newIPRateLimiter(2, 1.0, 2.0, func() time.Time { return now })

	// Burst of 2 allowed, 3rd denied.
	if !limiter.Allow("1.1.1.1") {
		t.Fatal("expected 1st burst request to succeed")
	}
	if !limiter.Allow("1.1.1.1") {
		t.Fatal("expected 2nd burst request to succeed")
	}
	if limiter.Allow("1.1.1.1") {
		t.Fatal("expected 3rd immediate request to be rate-limited")
	}

	// Advance 1s refills 1 token.
	now = now.Add(time.Second)
	if !limiter.Allow("1.1.1.1") {
		t.Fatal("expected request after 1s refill to succeed")
	}
	if limiter.Allow("1.1.1.1") {
		t.Fatal("expected second request after 1s refill to be denied")
	}

	// Adding 2 more distinct keys evicts the LRU key ("1.1.1.1" once touched less recently).
	if !limiter.Allow("2.2.2.2") {
		t.Fatal("expected 2.2.2.2 to succeed")
	}
	if !limiter.Allow("") { // empty key normalizes to "unknown" and evicts oldest ("1.1.1.1").
		t.Fatal("expected empty key to succeed")
	}
	if _, ok := limiter.entries["1.1.1.1"]; ok {
		t.Fatal("expected LRU entry 1.1.1.1 to be evicted at maxEntries=2")
	}
}

func TestGiteaLookupCacheTTLInvalidationAndSlotCancel(t *testing.T) {
	var cache forgeLookupCache
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	// Account hit, expiry, and stale-generation write rejection.
	_, ok, gen := cache.getUser(forge.Gitea, now)
	if ok {
		t.Fatal("expected empty account miss")
	}
	cache.setUser(forge.Gitea, forge.User{Login: "merger"}, now.Add(30*time.Second), gen)
	if user, ok, _ := cache.getUser(forge.Gitea, now.Add(10*time.Second)); !ok || user.Login != "merger" {
		t.Fatalf("expected account hit, got (%+v, %v)", user, ok)
	}
	if _, ok, _ := cache.getUser(forge.Gitea, now.Add(31*time.Second)); ok {
		t.Fatal("expected account miss after TTL expiry")
	}

	// Generation invalidation races an in-flight lookup: set with stale gen must be ignored.
	_, _, staleGen := cache.getAccess(forge.Gitea, "Owner/Repo", now)
	cache.invalidateRepo("owner/repo")
	cache.setAccess(forge.Gitea, "owner/repo", forge.Access{DefaultBranch: "main"}, now.Add(30*time.Second), staleGen)
	if _, ok, _ := cache.getAccess(forge.Gitea, "owner/repo", now); ok {
		t.Fatal("stale generation write should not populate access cache")
	}

	// A fresh generation populates access, case-insensitively; clear wipes
	// every entry and bumps the generation.
	freshGen := cache.generation()
	cache.setAccess(forge.Gitea, "Owner/Repo", forge.Access{DefaultBranch: "main"}, now.Add(30*time.Second), freshGen)
	cache.setUser(forge.Gitea, forge.User{Login: "merger"}, now.Add(30*time.Second), freshGen)
	if access, ok, _ := cache.getAccess(forge.Gitea, "owner/repo", now); !ok || access.DefaultBranch != "main" {
		t.Fatalf("expected access hit, got (%+v, %v)", access, ok)
	}
	cache.clear()
	if _, ok, _ := cache.getAccess(forge.Gitea, "owner/repo", now); ok {
		t.Fatal("expected access cache to be cleared")
	}
	if _, ok, _ := cache.getUser(forge.Gitea, now); ok {
		t.Fatal("expected account cache to be cleared")
	}

	// refreshRequested parses query flag.
	if refreshRequested(nil) {
		t.Fatal("refreshRequested(nil) should be false")
	}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"?refresh=1", true},
		{"?refresh=TRUE", true},
		{"?refresh=0", false},
		{"", false},
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup"+tc.query, nil)
		if got := refreshRequested(r); got != tc.want {
			t.Fatalf("refreshRequested(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}

	// acquireForgeSlot returns ctx.Err() when semaphore is full and context cancels.
	srv := &Server{forgeSem: make(chan struct{}, 1)}
	release, err := srv.acquireForgeSlot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	cancelCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := srv.acquireForgeSlot(cancelCtx); err == nil {
		t.Fatal("expected acquireForgeSlot to fail on cancelled context when full")
	}
}
