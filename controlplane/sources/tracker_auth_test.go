package sources

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

// rejectedToken is a tracker whose code host rejects the control plane's token.
type rejectedToken struct{ *GiteaIssues }

func (rejectedToken) Assignments(context.Context, time.Time) ([]Assignment, error) {
	return nil, &forge.Error{Kind: forge.ErrorAuth, Account: forge.MergingAccount, Host: "gitea.test", Operation: "list issues", Status: 401, Detail: "invalid token"}
}

func TestPollerWaitsFiveMinutesAfterARejectedTokenAndSaysWhichToken(t *testing.T) {
	p := newIssuesPolling(t)
	p.poller.Tracker = rejectedToken{p.tracker}
	var waits []time.Duration
	p.poller.sleep = func(_ context.Context, d time.Duration) bool {
		waits = append(waits, d)
		return len(waits) < 2
	}
	p.poller.Run(t.Context())
	if want := []time.Duration{maxBackoff, maxBackoff}; !slices.Equal(waits, want) {
		t.Fatalf("waits = %v, want %v", waits, want)
	}
	if log := p.log.String(); !strings.Contains(log, "The control plane's GITEA_TOKEN for gitea.test") || !strings.Contains(log, "next poll in 5m0s") {
		t.Fatalf("log does not say which token to replace:\n%s", log)
	}
}
