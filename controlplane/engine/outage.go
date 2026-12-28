package engine

import (
	"context"
	"time"

	"github.com/codedone-organization/m-factory/shared/metrics"
)

const (
	// maxOutageBackoff caps the wait between ticks while the database is
	// unreachable.
	maxOutageBackoff = 30 * time.Second
	// outageLogInterval is how often a database outage that goes on is
	// logged again.
	outageLogInterval = 5 * time.Minute
	// outagePingTimeout bounds the ping that tells an unreachable database
	// from a tick that failed for another reason.
	outagePingTimeout = 2 * time.Second
)

// outage is what the engine keeps while its database is unreachable.
type outage struct {
	since    time.Time
	failures int
	logged   time.Time
}

// afterTick records how a tick went and returns how long to wait before the
// next one. A tick that fails because the database is unreachable backs off
// exponentially up to maxOutageBackoff, and the outage is logged when it
// starts, every outageLogInterval while it lasts, and when it ends, instead of
// every second. Any other failure is logged and the next tick comes as usual.
func (e *Engine) afterTick(ctx context.Context, err error) time.Duration {
	if err != nil {
		metrics.EngineTickErrors.Inc()
		pingCtx, cancel := context.WithTimeout(ctx, outagePingTimeout)
		pingErr := e.Store.Ping(pingCtx)
		cancel()
		if pingErr != nil && ctx.Err() == nil {
			return e.databaseDown(err)
		}
	}
	e.databaseUp()
	if err != nil {
		e.logf("m-factory: engine: %v\n", err)
	}
	return tickInterval
}

func (e *Engine) databaseDown(err error) time.Duration {
	now := e.now()
	down := &e.outage
	if down.since.IsZero() {
		down.since = now
	}
	down.failures++
	wait := min(tickInterval<<min(down.failures, 6), maxOutageBackoff)
	if down.logged.IsZero() || now.Sub(down.logged) >= outageLogInterval {
		down.logged = now
		e.logf("m-factory: engine: the database is unreachable since %s (%v); jobs are not queued, leases do not expire and gates do not time out until it answers. Retrying every %s at most. Check that the database in server.database or DATABASE_URL is running and reachable from the control plane; GET /readyz reports when it answers again\n",
			down.since.UTC().Format(time.RFC3339), err, maxOutageBackoff)
	}
	return wait
}

func (e *Engine) databaseUp() {
	if e.outage.since.IsZero() {
		return
	}
	e.logf("m-factory: engine: the database answers again after %s unreachable\n", e.now().Sub(e.outage.since).Round(time.Second))
	e.outage = outage{}
}
