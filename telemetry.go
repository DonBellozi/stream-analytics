package main

import (
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

var bounds = [...]float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1}

type telemetry struct {
	mu                      sync.Mutex
	buckets                 [len(bounds)]uint64
	ok, errors              uint64
	seconds                 float64
	anomalies, hits, misses atomic.Uint64
}

func (m *telemetry) observe(d time.Duration, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ok {
		m.ok++
	} else {
		m.errors++
	}
	m.seconds += d.Seconds()
	for i, limit := range bounds {
		if d.Seconds() <= limit {
			m.buckets[i]++
		}
	}
}

func (m *telemetry) serve(w http.ResponseWriter, _ *http.Request) {
	m.mu.Lock()
	ok, failed, seconds, buckets := m.ok, m.errors, m.seconds, m.buckets
	m.mu.Unlock()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# TYPE stream_requests_total counter\nstream_requests_total{outcome=\"ok\"} %d\nstream_requests_total{outcome=\"error\"} %d\n", ok, failed)
	fmt.Fprintf(w, "# TYPE stream_anomalies_total counter\nstream_anomalies_total %d\n", m.anomalies.Load())
	fmt.Fprintf(w, "# TYPE stream_cache_requests_total counter\nstream_cache_requests_total{outcome=\"hit\"} %d\nstream_cache_requests_total{outcome=\"miss\"} %d\n", m.hits.Load(), m.misses.Load())
	fmt.Fprintln(w, "# TYPE stream_request_duration_seconds histogram")
	for i, limit := range bounds {
		fmt.Fprintf(w, "stream_request_duration_seconds_bucket{le=\"%g\"} %d\n", limit, buckets[i])
	}
	fmt.Fprintf(w, "stream_request_duration_seconds_bucket{le=\"+Inf\"} %d\nstream_request_duration_seconds_sum %g\nstream_request_duration_seconds_count %d\n", ok+failed, seconds, ok+failed)
}
