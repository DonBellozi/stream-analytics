package main

import (
	"context"
	"math"
	"sync"
	"time"
)

const windowSize = 50
const threshold = 2.0

type Event struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu"`
	RPS       float64   `json:"rps"`
}

type Snapshot struct {
	Count     int       `json:"window_count"`
	Processed uint64    `json:"processed"`
	Anomalies uint64    `json:"anomalies"`
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu_average"`
	Forecast  float64   `json:"rps_forecast"`
	Z         *float64  `json:"z_score"`
	Anomaly   bool      `json:"anomaly"`
	Ready     bool      `json:"baseline_ready"`
}

type window struct {
	events [windowSize]Event
	next   int
	last   Snapshot
}

// One worker owns the window. Each request is scored against the previous
// 50 observations, then contributes to the next forecast.
func (w *window) observe(e Event) Snapshot {
	out := w.last
	out.Timestamp = e.Timestamp
	out.Ready = out.Count == windowSize
	out.Anomaly, out.Z = false, nil
	if out.Ready {
		mean, _, sigma := w.statistics()
		if sigma > 1e-9 {
			z := (e.RPS - mean) / sigma
			out.Z, out.Anomaly = &z, math.Abs(z) > threshold
		} else {
			out.Anomaly = math.Abs(e.RPS-mean) > 1e-9
		}
	}
	if out.Anomaly {
		out.Anomalies++
	}
	w.events[w.next] = e
	w.next = (w.next + 1) % windowSize
	out.Count = min(out.Count+1, windowSize)
	out.Processed++
	w.last.Count = out.Count
	out.Forecast, out.CPU, _ = w.statistics()
	w.last = out
	return out
}

func (w *window) statistics() (mean, cpu, sigma float64) {
	var m2 float64
	for i, e := range w.events[:w.last.Count] {
		n := float64(i + 1)
		delta := e.RPS - mean
		mean += delta / n
		m2 += delta * (e.RPS - mean)
		cpu += (e.CPU - cpu) / n
	}
	return mean, cpu, math.Sqrt(m2 / float64(w.last.Count))
}

type job struct {
	event  Event
	result chan Snapshot
}

type analyzer struct {
	jobs   chan job
	mu     sync.RWMutex
	window window
}

func newAnalyzer(ctx context.Context) *analyzer {
	a := &analyzer{jobs: make(chan job, 256)}
	go a.run(ctx)
	return a
}

func (a *analyzer) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-a.jobs:
			a.mu.Lock()
			out := a.window.observe(j.event)
			a.mu.Unlock()
			j.result <- out
		}
	}
}

func (a *analyzer) latest() Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.window.last
}

func (a *analyzer) details() (Snapshot, []Event) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	w := &a.window
	events := make([]Event, w.last.Count)
	start := (w.next + windowSize - w.last.Count) % windowSize
	for i := range events {
		events[i] = w.events[(start+i)%windowSize]
	}
	return w.last, events
}
