package metrics

import (
	"strings"
	"sync"
	"testing"
)

func TestRegistryWritesTextExpositionFormat(t *testing.T) {
	registry := NewRegistry()
	requests := registry.Counter("test_requests_total", "Requests by route.", "route", "code")
	durations := registry.Histogram("test_duration_seconds", "How long requests took.", []float64{0.5, 1}, "route")
	requests.Inc("GET /a", "2xx")
	requests.Add(2, "GET /a", "2xx")
	requests.Inc(`GET /"b"`, "5xx")
	durations.Observe(0.25, "GET /a")
	durations.Observe(0.5, "GET /a")
	durations.Observe(0.75, "GET /a")
	durations.Observe(3, "GET /a")

	var out strings.Builder
	if err := registry.Write(&out); err != nil {
		t.Fatal(err)
	}
	want := `# HELP test_requests_total Requests by route.
# TYPE test_requests_total counter
test_requests_total{route="GET /\"b\"",code="5xx"} 1
test_requests_total{route="GET /a",code="2xx"} 3
# HELP test_duration_seconds How long requests took.
# TYPE test_duration_seconds histogram
test_duration_seconds_bucket{route="GET /a",le="0.5"} 2
test_duration_seconds_bucket{route="GET /a",le="1"} 3
test_duration_seconds_bucket{route="GET /a",le="+Inf"} 4
test_duration_seconds_sum{route="GET /a"} 4.5
test_duration_seconds_count{route="GET /a"} 4
`
	if out.String() != want {
		t.Fatalf("exposition =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestCounterWithoutLabelsAndGauge(t *testing.T) {
	registry := NewRegistry()
	errors := registry.Counter("test_errors_total", "Errors.\nSecond line.")
	errors.Inc()
	var out strings.Builder
	if err := registry.Write(&out); err != nil {
		t.Fatal(err)
	}
	if err := WriteGauge(&out, "test_up", "Whether it is up.", Sample{Value: 1}, Sample{Labels: []string{"state", "new"}, Value: 2}); err != nil {
		t.Fatal(err)
	}
	want := `# HELP test_errors_total Errors.\nSecond line.
# TYPE test_errors_total counter
test_errors_total 1
# HELP test_up Whether it is up.
# TYPE test_up gauge
test_up 1
test_up{state="new"} 2
`
	if out.String() != want {
		t.Fatalf("exposition =\n%s\nwant\n%s", out.String(), want)
	}
}

func TestCounterIsSafeForConcurrentUse(t *testing.T) {
	registry := NewRegistry()
	counter := registry.Counter("test_total", "Total.", "kind")
	histogram := registry.Histogram("test_seconds", "Seconds.", []float64{1}, "kind")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 1000 {
				counter.Inc("a")
				histogram.Observe(0.5, "a")
				_ = registry.Write(&strings.Builder{})
			}
		})
	}
	wg.Wait()
	if got := counter.Value("a"); got != 8000 {
		t.Fatalf("count = %d, want 8000", got)
	}
}

func TestRegisteringANameTwicePanics(t *testing.T) {
	registry := NewRegistry()
	registry.Counter("test_total", "Total.")
	defer func() {
		if recover() == nil {
			t.Fatal("registering test_total twice did not panic")
		}
	}()
	registry.Counter("test_total", "Total.")
}

func TestStatusClass(t *testing.T) {
	for status, want := range map[int]string{200: "2xx", 302: "3xx", 404: "4xx", 503: "5xx", 0: "other"} {
		if got := StatusClass(status); got != want {
			t.Errorf("StatusClass(%d) = %q, want %q", status, got, want)
		}
	}
}
