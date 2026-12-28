package cli

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// An agent's provider can refuse work for a while: a usage limit (Claude's
// five-hour limit, a Codex plan limit), a rate limit or a spent quota. Such a
// failure is not the agent's: m-runner agent waits and runs it again until
// the limit lifts, or until the step's deadline ends the wait.

// limitSignals are what agents and their providers print when a limit stops
// them. They are matched case-insensitively against the end of the agent's
// output, and only when the agent failed.
var limitSignals = regexp.MustCompile(`(?i)(usage limit|rate[ _-]?limit|hit your (?:usage |5-hour |weekly )?limit|limit (?:reached|exceeded)|` +
	`(?:5|five)-hour limit|weekly limit|insufficient_quota|exceeded your current quota|quota exceeded|too many requests|` +
	`(?:http|status|error)[ :]*429\b|\b429 too many|overloaded_error|resource_exhausted)`)

// retryIn finds "try again in 5m", "retry after 30 seconds", "resets in 2h 10m".
var retryIn = regexp.MustCompile(`(?i)(?:try again|retry|resets?)\s+(?:in|after)\s+((?:\d+\s*(?:h|hours?|hrs?|m|min|mins|minutes?|s|sec|secs|seconds?)\s*,?\s*(?:and\s+)?)+)`)

var durationPart = regexp.MustCompile(`(?i)(\d+)\s*(h|hours?|hrs?|m|min|mins|minutes?|s|sec|secs|seconds?)`)

// limitBackoff is how long to wait before each retry when the provider does
// not say; after the last, every retry waits as long as the last.
var limitBackoff = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute}

// maxLimitWait caps one wait, whatever the provider says.
const maxLimitWait = 6 * time.Hour

// limitHit says whether output shows that a limit stopped the agent, and how
// long the provider asked to wait (zero when it did not say).
func limitHit(output string) (bool, time.Duration) {
	if !limitSignals.MatchString(output) {
		return false, 0
	}
	match := retryIn.FindAllStringSubmatch(output, -1)
	if len(match) == 0 {
		return true, 0
	}
	var wait time.Duration
	for _, part := range durationPart.FindAllStringSubmatch(match[len(match)-1][1], -1) {
		n, err := strconv.Atoi(part[1])
		if err != nil {
			continue
		}
		switch unit := strings.ToLower(part[2]); {
		case strings.HasPrefix(unit, "h"):
			wait += time.Duration(n) * time.Hour
		case strings.HasPrefix(unit, "m"):
			wait += time.Duration(n) * time.Minute
		default:
			wait += time.Duration(n) * time.Second
		}
	}
	return true, wait
}

// limitWait is the wait before retry number attempt (1 for the first), given
// what the provider asked for.
func limitWait(attempt int, asked time.Duration) time.Duration {
	if asked > 0 {
		// A little past the reset, so the retry does not arrive early.
		return min(asked+30*time.Second, maxLimitWait)
	}
	index := min(attempt-1, len(limitBackoff)-1)
	return limitBackoff[index]
}

// tail keeps the last bytes written to it, for looking for a limit message
// after the agent stops. It is safe for the stdout and stderr copies at once.
type tail struct {
	mu   sync.Mutex
	data []byte
	max  int
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, p...)
	if extra := len(t.data) - t.max; extra > 0 {
		t.data = append(t.data[:0], t.data[extra:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.data)
}

// runWithLimitRetry runs the agent with run, which writes its output to the
// writers it is given, and runs it again after a wait each time it fails on a
// provider limit. It stops waiting when ctx ends, and then returns the last
// result. note says what is happening, for the step's log.
func runWithLimitRetry(ctx context.Context, name string, stdout, stderr io.Writer, run func(stdout, stderr io.Writer) (int, error), sleep func(context.Context, time.Duration) bool) (int, error) {
	for attempt := 1; ; attempt++ {
		seen := &tail{max: 64 << 10}
		code, err := run(io.MultiWriter(stdout, seen), io.MultiWriter(stderr, seen))
		if err != nil || code == 0 {
			return code, err
		}
		hit, asked := limitHit(seen.String())
		if !hit {
			return code, nil
		}
		wait := limitWait(attempt, asked)
		fmt.Fprintf(stderr, "▸ agent %s stopped on a provider limit (exit %d); retry %d in %s, at %s\n",
			name, code, attempt, wait.Round(time.Second), time.Now().Add(wait).Format("15:04"))
		if !sleep(ctx, wait) {
			fmt.Fprintf(stderr, "▸ agent %s: the step's time ran out while waiting for the limit to lift\n", name)
			return code, nil
		}
	}
}

// sleepContext waits for d, or until ctx ends; it reports whether d passed.
func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
