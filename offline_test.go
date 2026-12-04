package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime/pprof"
	"sort"
	"sync"
	"testing"
	"time"
)

func TestHTTP(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{analysis: newAnalyzer(ctx), metrics: &telemetry{}, pod: "test"}
	h := a.routes()
	valid := []byte(`{"timestamp":"2026-11-30T00:00:00Z","cpu":0,"rps":0}`)
	for _, tc := range []struct {
		method, path string
		body         []byte
		want         int
	}{
		{"GET", "/healthz", nil, 204},
		{"POST", "/metrics", []byte(`{"timestamp":"2026-11-30T00:00:00Z","cpu":0}`), 400},
		{"POST", "/metrics", valid, 200},
		{"GET", "/metrics", nil, 200},
		{"GET", "/analyze", nil, 200},
		{"PUT", "/analyze", nil, 405},
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body)))
		if w.Code != tc.want {
			t.Errorf("%s %s = %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

// This listener carries HTTP/1.1 over Go pipes when TCP is unavailable.
type pipeListener struct {
	pending chan net.Conn
	done    chan struct{}
}

func (p *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-p.pending:
		return conn, nil
	case <-p.done:
		return nil, net.ErrClosed
	}
}
func (p *pipeListener) Close() error   { close(p.done); return nil }
func (p *pipeListener) Addr() net.Addr { return pipeAddress{} }

type pipeAddress struct{}

func (pipeAddress) Network() string { return "pipe" }
func (pipeAddress) String() string  { return "pipe" }

func (p *pipeListener) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case p.pending <- server:
		return client, nil
	case <-ctx.Done():
		client.Close()
		server.Close()
		return nil, ctx.Err()
	case <-p.done:
		client.Close()
		server.Close()
		return nil, net.ErrClosed
	}
}

func TestOfflineLoad(t *testing.T) {
	if os.Getenv("STREAM_PIPE_LOAD") != "1" {
		t.Skip("opt-in HTTP/1.1 in-process load, without TCP")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &app{analysis: newAnalyzer(ctx), metrics: &telemetry{}, pod: "pipe-test"}
	listener := &pipeListener{make(chan net.Conn), make(chan struct{})}
	server := &http.Server{Handler: a.routes(), ReadHeaderTimeout: time.Second}
	go server.Serve(listener)
	defer server.Close()
	transport := &http.Transport{DialContext: listener.dial, MaxIdleConnsPerHost: 64, MaxConnsPerHost: 128}
	client := &http.Client{Transport: transport, Timeout: time.Second}
	defer transport.CloseIdleConnections()
	save := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join("evidence", file), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string) []byte {
		t.Helper()
		resp, err := client.Get("http://stream.test" + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s status=%d error=%v", path, resp.StatusCode, err)
		}
		return body
	}
	if err := os.MkdirAll("evidence", 0755); err != nil {
		t.Fatal(err)
	}
	save("pipe-metrics-before.txt", get("/metrics"))
	profile, err := os.Create(filepath.Join("evidence", "pipe-cpu.pprof"))
	if err != nil {
		t.Fatal(err)
	}
	if err := pprof.StartCPUProfile(profile); err != nil {
		profile.Close()
		t.Fatal(err)
	}
	first := runPipeLoad(client, 1100, 30)
	pprof.StopCPUProfile()
	profile.Close()
	record := func(name string, result map[string]any) {
		t.Helper()
		b, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		save(name, b)
		t.Log(string(b))
	}
	record("pipe-load-1100.json", first)
	save("pipe-metrics-after-1100.txt", get("/metrics"))
	record("pipe-load-500.json", runPipeLoad(client, 500, 300))
	save("pipe-metrics-after.txt", get("/metrics"))
	save("pipe-analyze.json", get("/analyze"))
}

func runPipeLoad(client *http.Client, rate, seconds int) map[string]any {
	var mu sync.Mutex
	var done sync.WaitGroup
	total := rate * seconds
	latencies := make([]time.Duration, 0, total)
	slots := make(chan struct{}, 128)
	failed, skipped := 0, 0
	start := time.Now()
	for i := 0; i < total; i++ {
		time.Sleep(time.Until(start.Add(time.Duration(i) * time.Second / time.Duration(rate))))
		select {
		case slots <- struct{}{}:
		default:
			skipped++
			continue
		}
		done.Add(1)
		go func(i int) {
			defer done.Done()
			defer func() { <-slots }()
			value := 94 + i%13
			if i%97 == 0 {
				value += 46
			}
			sent := time.Now()
			body := fmt.Sprintf(`{"timestamp":%q,"cpu":42,"rps":%d}`, sent.UTC().Format(time.RFC3339Nano), value)
			resp, err := client.Post("http://stream.test/metrics", "application/json", bytes.NewBufferString(body))
			ok := false
			if err == nil {
				_, err = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				ok = resp.StatusCode == 200 && err == nil
			}
			mu.Lock()
			if ok {
				latencies = append(latencies, time.Since(sent))
			} else {
				failed++
			}
			mu.Unlock()
		}(i)
	}
	done.Wait()
	elapsed := time.Since(start).Seconds()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	ms := func(percent int) float64 {
		n := len(latencies)
		if n == 0 {
			return 0
		}
		return float64(latencies[(percent*n+99)/100-1]) / float64(time.Millisecond)
	}
	return map[string]any{
		"rate_target": rate, "duration_target_s": seconds, "elapsed_s": elapsed, "start_utc": start.UTC(),
		"scheduled": total, "http_200": len(latencies), "errors": failed, "skipped": skipped,
		"ok_rps": float64(len(latencies)) / elapsed, "ok_fraction": float64(len(latencies)) / float64(total),
		"p50_ms": ms(50), "p95_ms": ms(95), "p99_ms": ms(99), "transport": "HTTP/1.1 over net.Pipe",
	}
}
