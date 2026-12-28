package forge

import (
	"context"
	"testing"
	"time"
)

// SetMergeableWait shortens how long PullRequest waits for Gitea to settle
// whether a pull request can merge, for the length of a test.
func SetMergeableWait(t testing.TB, retries int, delay time.Duration) {
	oldRetries, oldDelay := mergeableRetries, mergeableDelay
	mergeableRetries, mergeableDelay = retries, delay
	t.Cleanup(func() { mergeableRetries, mergeableDelay = oldRetries, oldDelay })
}

// OnPullRead runs hook after each read of a pull request, for the length of a
// test.
func OnPullRead(t testing.TB, hook func()) {
	onPullRead = hook
	t.Cleanup(func() { onPullRead = nil })
}

// GiteaBranchProtection is the Gitea branch protection rule that applies to
// branch, which only a Gitea host reads.
func GiteaBranchProtection(ctx context.Context, host Host, repository, branch string) (*Protection, error) {
	return host.(*giteaHost).branchProtection(ctx, repository, branch)
}
