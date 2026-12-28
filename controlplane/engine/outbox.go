package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

const (
	// maxPostBytes keeps a comment to a size issue trackers accept.
	maxPostBytes = 60000
	// deliverBackoff keeps a code host outage to a few failed calls a minute.
	deliverBackoff = 30 * time.Second
	// deliverAuthBackoff is the wait after a code host rejected the token:
	// only an operator replacing it helps, and the messages wait for that.
	deliverAuthBackoff = 5 * time.Minute
)

// Poster posts a comment on an issue or PR on a code host.
type Poster func(ctx context.Context, forge, repository string, number int, body string) error

func (e *Engine) runDeliveries(ctx context.Context) {
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.deliverDue(ctx)
		}
	}
}

func (e *Engine) deliverDue(ctx context.Context) {
	if e.now().Before(e.deliverNext) {
		return
	}
	if err := e.Deliver(ctx); err != nil && ctx.Err() == nil {
		if onlyAuth(err) {
			// The code hosts that refused their token wait on their own,
			// so the others keep the usual cadence.
			e.logf("m-factory: post messages: %v; next try on that code host in %s\n", err, deliverAuthBackoff)
			return
		}
		e.deliverNext = e.now().Add(deliverBackoff)
		e.logf("m-factory: post messages: %v; next try in %s\n", err, deliverBackoff)
	}
}

// Deliver posts every waiting message. One failure does not hold up the rest,
// except a rejected token, which stops posting to that code host for
// deliverAuthBackoff and keeps its messages for when the token is replaced;
// other code hosts carry on. A crash between posting and recording can post a
// message twice.
func (e *Engine) Deliver(ctx context.Context) error {
	if e.Post == nil {
		return nil
	}
	messages, err := e.Store.UnpostedMessages(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, message := range messages {
		kind := forgeKind(message.Forge)
		if e.deliverPauses.paused(kind, e.now()) {
			continue
		}
		body := message.Body
		if len(body) > maxPostBytes {
			body = strings.ToValidUTF8(body[:maxPostBytes], "") + "\n[truncated]"
		}
		if err := e.Post(ctx, kind, message.Repo, message.Number, body); err != nil {
			if forge.IsPermanentClientError(err) {
				e.logf("m-factory: drop unpostable message for %s#%d: %v\n", message.Repo, message.Number, err)
				if markErr := e.Store.MarkPosted(ctx, message.EntryID); markErr != nil {
					failures = append(failures, markErr)
				}
				continue
			}
			failures = append(failures, fmt.Errorf("%s#%d: %w", message.Repo, message.Number, err))
			if forge.IsAuth(err) {
				e.deliverPauses.pause(kind, e.now().Add(deliverAuthBackoff))
			}
			continue
		}
		if err := e.Store.MarkPosted(ctx, message.EntryID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// hostPauses is until when each code host is left alone after it refused
// the token, so one revoked token does not hold up the other code hosts.
type hostPauses struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// paused reports whether kind is left alone at now.
func (p *hostPauses) paused(kind string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Before(p.until[kind])
}

// pause leaves kind alone until until.
func (p *hostPauses) pause(kind string, until time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.until == nil {
		p.until = map[string]time.Time{}
	}
	p.until[kind] = until
}

// onlyAuth reports whether every failure joined in err is a refused token.
func onlyAuth(err error) bool {
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		failures := joined.Unwrap()
		for _, failure := range failures {
			if !onlyAuth(failure) {
				return false
			}
		}
		return len(failures) > 0
	}
	return forge.IsAuth(err)
}
