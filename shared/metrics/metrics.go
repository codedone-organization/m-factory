// Package metrics keeps counters and histograms in memory and writes them in
// the Prometheus text exposition format (version 0.0.4), without a client
// library. It holds only what the control plane's GET /metrics reports.
//
// Every metric is safe for concurrent use. A label value set is fixed by the
// code that records it (a route pattern, a status class, an error kind), so
// the number of series stays bounded.
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// ContentType is the media type of the text exposition format.
const ContentType = "text/plain; version=0.0.4; charset=utf-8"

// Default holds the metrics the control plane's code records as it runs.
var Default = NewRegistry()

// Registry is an ordered set of metric families.
type Registry struct {
	mu       sync.Mutex
	families []family
	names    map[string]bool
}

type family interface {
	name() string
	write(w *bufio.Writer)
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{names: map[string]bool{}}
}

func (r *Registry) add(f family) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.names[f.name()] {
		panic("metrics: " + f.name() + " is registered twice")
	}
	r.names[f.name()] = true
	r.families = append(r.families, f)
}

// Write writes every family in the order they were registered.
func (r *Registry) Write(w io.Writer) error {
	r.mu.Lock()
	families := slices.Clone(r.families)
	r.mu.Unlock()
	buffered := bufio.NewWriter(w)
	for _, f := range families {
		f.write(buffered)
	}
	return buffered.Flush()
}

// Counter registers a counter with the given label names.
func (r *Registry) Counter(name, help string, labels ...string) *Counter {
	c := &Counter{vec: newVec[*atomic.Uint64](name, help, labels)}
	r.add(c)
	return c
}

// Histogram registers a histogram with the given upper bucket bounds, in
// increasing order, and label names.
func (r *Registry) Histogram(name, help string, buckets []float64, labels ...string) *Histogram {
	if !slices.IsSorted(buckets) {
		panic("metrics: " + name + " buckets are not sorted")
	}
	h := &Histogram{vec: newVec[*histogramSeries](name, help, labels), buckets: slices.Clone(buckets)}
	r.add(h)
	return h
}

// vec is a family's series, keyed by their label values.
type vec[T any] struct {
	familyName string
	help       string
	labels     []string
	mu         sync.RWMutex
	series     map[string]T
	values     map[string][]string
}

func newVec[T any](name, help string, labels []string) vec[T] {
	return vec[T]{familyName: name, help: help, labels: labels, series: map[string]T{}, values: map[string][]string{}}
}

func (v *vec[T]) name() string { return v.familyName }

// get returns the series for values, making it with create on first use.
func (v *vec[T]) get(values []string, create func() T) T {
	if len(values) != len(v.labels) {
		panic(fmt.Sprintf("metrics: %s wants %d label values, got %d", v.familyName, len(v.labels), len(values)))
	}
	key := strings.Join(values, "\xff")
	v.mu.RLock()
	series, ok := v.series[key]
	v.mu.RUnlock()
	if ok {
		return series
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if series, ok := v.series[key]; ok {
		return series
	}
	series = create()
	v.series[key] = series
	v.values[key] = slices.Clone(values)
	return series
}

// sorted returns the series and their label values in a stable order.
func (v *vec[T]) sorted() ([]T, [][]string) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	keys := make([]string, 0, len(v.series))
	for key := range v.series {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	series := make([]T, len(keys))
	values := make([][]string, len(keys))
	for i, key := range keys {
		series[i] = v.series[key]
		values[i] = v.values[key]
	}
	return series, values
}

// Counter is a family of monotonically increasing counts.
type Counter struct {
	vec[*atomic.Uint64]
}

// Add adds n to the series with these label values.
func (c *Counter) Add(n uint64, values ...string) {
	c.get(values, func() *atomic.Uint64 { return new(atomic.Uint64) }).Add(n)
}

// Inc adds one to the series with these label values.
func (c *Counter) Inc(values ...string) { c.Add(1, values...) }

// Value is the series' count, for tests.
func (c *Counter) Value(values ...string) uint64 {
	return c.get(values, func() *atomic.Uint64 { return new(atomic.Uint64) }).Load()
}

func (c *Counter) write(w *bufio.Writer) {
	writeHeader(w, c.familyName, c.help, "counter")
	series, values := c.sorted()
	for i, s := range series {
		writeSample(w, c.familyName, c.labels, values[i], "", "", float64(s.Load()))
	}
}

// Histogram is a family of observation distributions.
type Histogram struct {
	vec[*histogramSeries]
	buckets []float64
}

type histogramSeries struct {
	mu     sync.Mutex
	counts []uint64
	count  uint64
	sum    float64
}

// Observe records value in the series with these label values.
func (h *Histogram) Observe(value float64, values ...string) {
	series := h.get(values, func() *histogramSeries { return &histogramSeries{counts: make([]uint64, len(h.buckets))} })
	index, _ := slices.BinarySearch(h.buckets, value)
	series.mu.Lock()
	if index < len(series.counts) {
		series.counts[index]++
	}
	series.count++
	series.sum += value
	series.mu.Unlock()
}

func (h *Histogram) write(w *bufio.Writer) {
	writeHeader(w, h.familyName, h.help, "histogram")
	series, values := h.sorted()
	for i, s := range series {
		s.mu.Lock()
		counts, count, sum := slices.Clone(s.counts), s.count, s.sum
		s.mu.Unlock()
		var cumulative uint64
		for b, bound := range h.buckets {
			cumulative += counts[b]
			writeSample(w, h.familyName+"_bucket", h.labels, values[i], "le", formatFloat(bound), float64(cumulative))
		}
		writeSample(w, h.familyName+"_bucket", h.labels, values[i], "le", "+Inf", float64(count))
		writeSample(w, h.familyName+"_sum", h.labels, values[i], "", "", sum)
		writeSample(w, h.familyName+"_count", h.labels, values[i], "", "", float64(count))
	}
}

// Sample is one series of a gauge computed when the metrics are read.
type Sample struct {
	// Labels are label name and value pairs.
	Labels []string
	Value  float64
}

// WriteGauge writes a gauge family whose samples were computed for this
// read, such as counts from the database.
func WriteGauge(w io.Writer, name, help string, samples ...Sample) error {
	buffered := bufio.NewWriter(w)
	writeHeader(buffered, name, help, "gauge")
	for _, sample := range samples {
		if len(sample.Labels)%2 != 0 {
			panic("metrics: " + name + " labels are not name and value pairs")
		}
		var names, values []string
		for i := 0; i < len(sample.Labels); i += 2 {
			names = append(names, sample.Labels[i])
			values = append(values, sample.Labels[i+1])
		}
		writeSample(buffered, name, names, values, "", "", sample.Value)
	}
	return buffered.Flush()
}

func writeHeader(w *bufio.Writer, name, help, kind string) {
	w.WriteString("# HELP " + name + " " + escapeHelp(help) + "\n")
	w.WriteString("# TYPE " + name + " " + kind + "\n")
}

func writeSample(w *bufio.Writer, name string, labels, values []string, extraName, extraValue string, value float64) {
	w.WriteString(name)
	if len(labels) > 0 || extraName != "" {
		w.WriteByte('{')
		for i, label := range labels {
			if i > 0 {
				w.WriteByte(',')
			}
			w.WriteString(label + `="` + escapeLabel(values[i]) + `"`)
		}
		if extraName != "" {
			if len(labels) > 0 {
				w.WriteByte(',')
			}
			w.WriteString(extraName + `="` + extraValue + `"`)
		}
		w.WriteByte('}')
	}
	w.WriteByte(' ')
	w.WriteString(formatFloat(value))
	w.WriteByte('\n')
}

func formatFloat(value float64) string {
	switch {
	case math.IsInf(value, 1):
		return "+Inf"
	case math.IsInf(value, -1):
		return "-Inf"
	case math.IsNaN(value):
		return "NaN"
	}
	return strconv.FormatFloat(value, 'g', -1, 64)
}

var (
	helpEscaper  = strings.NewReplacer(`\`, `\\`, "\n", `\n`)
	labelEscaper = strings.NewReplacer(`\`, `\\`, "\n", `\n`, `"`, `\"`)
)

func escapeHelp(text string) string  { return helpEscaper.Replace(text) }
func escapeLabel(text string) string { return labelEscaper.Replace(text) }

// StatusClass is an HTTP status's class label: 2xx, 3xx, 4xx or 5xx.
func StatusClass(status int) string {
	if status < 100 || status > 599 {
		return "other"
	}
	return strconv.Itoa(status/100) + "xx"
}
