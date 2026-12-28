package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"
)

func TestLimitHitKnowsProviderLimits(t *testing.T) {
	for _, c := range []struct {
		output string
		hit    bool
		wait   time.Duration
	}{
		{"ERROR: You've hit your usage limit. Upgrade to Pro or try again in 2h 15m.", true, 2*time.Hour + 15*time.Minute},
		{"Claude AI usage limit reached|1765900000", true, 0},
		{"API Error: 429 Too Many Requests", true, 0},
		{`{"type":"error","error":{"type":"rate_limit_error"}} retry after 30 seconds`, true, 30 * time.Second},
		{"You exceeded your current quota, please check your plan", true, 0},
		{"5-hour limit reached ∙ resets in 47 min", true, 47 * time.Minute},
		{"error: stream disconnected: overloaded_error", true, 0},
		{"tests failed: expected 429 items, got 428", false, 0},
		{"panic: index out of range", false, 0},
	} {
		hit, wait := limitHit(c.output)
		if hit != c.hit || wait != c.wait {
			t.Errorf("limitHit(%q) = %v, %s; want %v, %s", c.output, hit, wait, c.hit, c.wait)
		}
	}
}

func TestLimitWaitBacksOffAndFollowsTheProvider(t *testing.T) {
	want := []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute, 15 * time.Minute}
	for i, w := range want {
		if got := limitWait(i+1, 0); got != w {
			t.Fatalf("limitWait(%d) = %s, want %s", i+1, got, w)
		}
	}
	if got := limitWait(1, 10*time.Minute); got != 10*time.Minute+30*time.Second {
		t.Fatalf("asked 10m: %s", got)
	}
	if got := limitWait(1, 48*time.Hour); got != maxLimitWait {
		t.Fatalf("asked 48h: %s", got)
	}
}

// fakeAgent fails with outputs in turn, then succeeds.
func fakeAgent(outputs ...string) (func(stdout, stderr io.Writer) (int, error), *int) {
	calls := 0
	return func(stdout, stderr io.Writer) (int, error) {
		calls++
		if calls <= len(outputs) {
			fmt.Fprintln(stderr, outputs[calls-1])
			return 1, nil
		}
		fmt.Fprintln(stdout, "done")
		return 0, nil
	}, &calls
}

func TestRunWithLimitRetryWaitsUntilTheLimitLifts(t *testing.T) {
	run, calls := fakeAgent("You've hit your usage limit. Try again in 3m.", "429 Too Many Requests")
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) bool { waits = append(waits, d); return true }
	var stdout, stderr bytes.Buffer
	code, err := runWithLimitRetry(context.Background(), "developer", &stdout, &stderr, run, sleep)
	if err != nil || code != 0 || *calls != 3 {
		t.Fatalf("code = %d, err = %v, calls = %d", code, err, *calls)
	}
	if len(waits) != 2 || waits[0] != 3*time.Minute+30*time.Second || waits[1] != 2*time.Minute {
		t.Fatalf("waits = %v", waits)
	}
	if !strings.Contains(stderr.String(), "agent developer stopped on a provider limit (exit 1); retry 1 in 3m30s") || !strings.Contains(stdout.String(), "done") {
		t.Fatalf("stderr = %q stdout = %q", stderr.String(), stdout.String())
	}
}

func TestRunWithLimitRetryLeavesOtherFailuresAlone(t *testing.T) {
	run, calls := fakeAgent("compile error: undefined: foo")
	sleep := func(context.Context, time.Duration) bool { t.Fatal("slept on an ordinary failure"); return true }
	code, err := runWithLimitRetry(context.Background(), "developer", io.Discard, io.Discard, run, sleep)
	if err != nil || code != 1 || *calls != 1 {
		t.Fatalf("code = %d, err = %v, calls = %d", code, err, *calls)
	}
}

func TestRunWithLimitRetryStopsAtTheDeadline(t *testing.T) {
	run, calls := fakeAgent("usage limit reached", "usage limit reached")
	sleep := func(context.Context, time.Duration) bool { return false }
	var stderr bytes.Buffer
	code, err := runWithLimitRetry(context.Background(), "qa", io.Discard, &stderr, run, sleep)
	if err != nil || code != 1 || *calls != 1 || !strings.Contains(stderr.String(), "time ran out") {
		t.Fatalf("code = %d, err = %v, calls = %d, stderr = %q", code, err, *calls, stderr.String())
	}
}

func TestSleepContextEndsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepContext(ctx, time.Hour) {
		t.Fatal("sleepContext outlived its context")
	}
	if !sleepContext(context.Background(), time.Millisecond) {
		t.Fatal("sleepContext did not wait")
	}
}
