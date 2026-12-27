// Package metrics is a minimal Prometheus-text registry (FR17 §3.3) with
// bounded cardinality by construction: label values come only from small
// code-side enums (operations, statuses, phases) — user/migration/item IDs,
// names, and emails are structurally unlabelable here.
package metrics

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
)

func splitLabelKey(key string) (name, inner string) {
	i := strings.Index(key, "{")
	if i < 0 {
		return key, ""
	}
	return key[:i], strings.TrimSuffix(key[i+1:], "}")
}

var histogramBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

type histogram struct {
	counts []uint64 // per finite bucket (le)
	sum    float64
	count  uint64
}

// Registry holds counters and histograms; nil-safe via methods on a
// zero-value? No — construct with New (methods tolerate nil receiver).
type Registry struct {
	mu         sync.Mutex
	counters   map[string]int64
	histograms map[string]*histogram
}

func New() *Registry {
	return &Registry{counters: map[string]int64{}, histograms: map[string]*histogram{}}
}

func labelKey(name string, labels map[string]string) string {
	if len(labels) == 0 {
		return name
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString(name)
	b.WriteString("{")
	for i, k := range keys {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, "%s=%q", k, labels[k])
	}
	b.WriteString("}")
	return b.String()
}

// Inc adds delta to a counter. Safe on nil receiver (no-op).
func (r *Registry) Inc(name string, labels map[string]string, delta int64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.counters[labelKey(name, labels)] += delta
}

// Observe records one histogram observation (seconds).
func (r *Registry) Observe(name string, labels map[string]string, seconds float64) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := labelKey(name, labels)
	h, ok := r.histograms[key]
	if !ok {
		h = &histogram{counts: make([]uint64, len(histogramBuckets))}
		r.histograms[key] = h
	}
	for i, bound := range histogramBuckets {
		if seconds <= bound {
			h.counts[i]++
		}
	}
	h.sum += seconds
	h.count++
}

// Sample is one exposition series from a Collector (DB-derived gauges).
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
}

// ItemOutcome increments one of the FR17 §3.3 item-outcome counters
// (kind = "attempts" | "retries" | "permanent_failures") with the bounded
// {operation, error_code} label pair. Values are code-side literals only —
// IDs, names, and emails are structurally unlabelable (E2). Nil-safe.
func (r *Registry) ItemOutcome(operation, kind, code string, n int64) {
	if r == nil || n == 0 {
		return
	}
	if code == "" {
		code = "none"
	}
	r.Inc("driveshift_item_"+kind+"_total",
		map[string]string{"operation": operation, "error_code": code}, n)
}

// Collector computes gauge samples at scrape time.
type Collector func() []Sample

// HTTPHandler serves Prometheus text exposition (counters, histograms,
// collector gauges, process defaults). When token is non-empty, a matching
// `Authorization: Bearer <token>` is required (FR17 E6: /metrics must not be
// public in production; unset token = open, for loopback dev only).
func (r *Registry) HTTPHandler(token string, collectors ...Collector) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		if token != "" && req.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var sb strings.Builder
		sb.WriteString("# TYPE driveshift_worker_up gauge\ndriveshift_worker_up 1\n")
		r.Render(&sb, collectors...)
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		_, _ = w.Write([]byte(sb.String()))
	}
}

// Render writes the exposition format.
func (r *Registry) Render(sb *strings.Builder, collectors ...Collector) {
	if r != nil {
		r.mu.Lock()
		// Counters grouped by metric name for TYPE lines.
		byName := map[string][]string{}
		for k := range r.counters {
			name, _ := splitLabelKey(k)
			byName[name] = append(byName[name], k)
		}
		names := make([]string, 0, len(byName))
		for n := range byName {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(sb, "# TYPE %s counter\n", name)
			keys := byName[name]
			sort.Strings(keys)
			for _, k := range keys {
				fmt.Fprintf(sb, "%s %d\n", k, r.counters[k])
			}
		}
		if len(r.histograms) > 0 {
			sb.WriteString("# TYPE driveshift_drive_api_request_duration_seconds histogram\n")
			hkeys := make([]string, 0, len(r.histograms))
			for k := range r.histograms {
				hkeys = append(hkeys, k)
			}
			sort.Strings(hkeys)
			for _, k := range hkeys {
				h := r.histograms[k]
				name, inner := splitLabelKey(k)
				joinLabels := func(extra string) string {
					if inner == "" {
						return "{" + extra + "}"
					}
					return "{" + inner + "," + extra + "}"
				}
				for i, bound := range histogramBuckets {
					fmt.Fprintf(sb, "%s_bucket%s %d\n", name, joinLabels(fmt.Sprintf("le=%q", formatBound(bound))), h.counts[i])
				}
				fmt.Fprintf(sb, "%s_bucket%s %d\n", name, joinLabels(`le="+Inf"`), h.count)
				if inner == "" {
					fmt.Fprintf(sb, "%s_sum %f\n%s_count %d\n", name, h.sum, name, h.count)
				} else {
					fmt.Fprintf(sb, "%s_sum{%s} %f\n%s_count{%s} %d\n", name, inner, h.sum, name, inner, h.count)
				}
			}
		}
		r.mu.Unlock()
	}
	for _, c := range collectors {
		if c == nil {
			continue
		}
		for _, s := range c() {
			fmt.Fprintf(sb, "# TYPE %s gauge\n", s.Name)
			fmt.Fprintf(sb, "%s %v\n", labelKey(s.Name, s.Labels), formatValue(s.Value))
		}
	}
}

func formatBound(b float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", b), "0"), ".")
}

func formatValue(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%f", v)
}
