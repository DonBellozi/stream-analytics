package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

type app struct {
	analysis *analyzer
	metrics  *telemetry
	cache    reportCache
	pod      string
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := &app{analysis: newAnalyzer(context.Background()), metrics: &telemetry{}, pod: env("POD_NAME", "local")}
	if addr := os.Getenv("REDIS_ADDR"); addr != "" {
		a.cache = newRedisCache(addr, a.pod+":"+strconv.FormatInt(time.Now().UnixNano(), 10))
	}
	server := &http.Server{
		Addr: env("HTTP_ADDR", ":8080"), Handler: a.routes(),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second,
	}
	if os.Getenv("PPROF") == "1" {
		startPprof()
	}
	go func() {
		log.Printf("listening on %s pod=%s redis=%t", server.Addr, a.pod, a.cache != nil)
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		log.Print(err)
	}
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /metrics", a.ingest)
	mux.HandleFunc("GET /metrics", a.metrics.serve)
	mux.HandleFunc("GET /analyze", a.analyze)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func startPprof() {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	server := &http.Server{Addr: "127.0.0.1:6060", Handler: mux, ReadHeaderTimeout: 3 * time.Second}
	go func() { log.Print(server.ListenAndServe()) }()
}

type input struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       *float64  `json:"cpu"`
	RPS       *float64  `json:"rps"`
}

func (a *app) ingest(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ok := false
	defer func() { a.metrics.observe(time.Since(start), ok) }()
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	var payload input
	if err := dec.Decode(&payload); err != nil || dec.Decode(new(any)) != io.EOF ||
		payload.Timestamp.IsZero() || payload.CPU == nil || payload.RPS == nil ||
		*payload.CPU < 0 || *payload.CPU > 100 || *payload.RPS < 0 || *payload.RPS > 1e9 {
		http.Error(w, "expected RFC3339 timestamp, CPU 0..100 and RPS 0..1e9", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	work := job{Event{payload.Timestamp, *payload.CPU, *payload.RPS}, make(chan Snapshot, 1)}
	select {
	case a.analysis.jobs <- work:
	default:
		http.Error(w, "analytics queue full", http.StatusServiceUnavailable)
		return
	}
	select {
	case result := <-work.result:
		ok = true
		if result.Anomaly {
			a.metrics.anomalies.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Pod", a.pod)
		_ = json.NewEncoder(w).Encode(result)
	case <-ctx.Done():
		http.Error(w, "analytics timeout", http.StatusServiceUnavailable)
	}
}

func (a *app) analyze(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Pod", a.pod)
	w.Header().Set("Cache-Control", "no-store")
	revision := a.analysis.latest().Processed
	cacheMode := "BYPASS"
	useCache := a.cache != nil && r.URL.Query().Get("cache") != "off"
	if useCache {
		if cached := a.cache.get(r.Context(), revision); cached != nil {
			a.metrics.hits.Add(1)
			w.Header().Set("X-Cache", "HIT")
			_, _ = w.Write(cached)
			return
		}
		cacheMode = "MISS"
	}
	latest, events := a.analysis.details()
	body, err := json.Marshal(struct {
		Pod string `json:"pod"`
		Snapshot
		Window []Event `json:"window"`
	}{a.pod, latest, events})
	if err != nil {
		http.Error(w, "cannot encode report", http.StatusInternalServerError)
		return
	}
	if useCache {
		a.metrics.misses.Add(1)
		a.cache.set(r.Context(), latest.Processed, body)
	}
	w.Header().Set("X-Cache", cacheMode)
	_, _ = w.Write(body)
}
