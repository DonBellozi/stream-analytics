// Fixed-rate HTTP generator for a local run without Docker.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"
)

type result struct {
	status  int
	latency time.Duration
}

func main() {
	endpoint := flag.String("url", "http://127.0.0.1:8080/metrics", "POST endpoint")
	rate := flag.Int("rps", 1100, "scheduled requests per second")
	duration := flag.Duration("duration", 30*time.Second, "scheduling duration")
	flag.Parse()
	if *rate < 1 || *rate > 10000 || *duration < time.Second || *duration > time.Hour {
		fmt.Fprintln(os.Stderr, "use 1..10000 RPS and 1s..1h")
		os.Exit(2)
	}
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		MaxIdleConns: 256, MaxIdleConnsPerHost: 128, MaxConnsPerHost: 256,
	}}
	defer client.CloseIdleConnections()
	pending := make(chan struct{}, 256)
	var workers sync.WaitGroup
	var mu sync.Mutex
	var latencies []time.Duration
	counts := make(map[int]int)
	start := time.Now()
	total := int(*duration * time.Duration(*rate) / time.Second)
	dropped := 0
	for i := 0; i < total; i++ {
		time.Sleep(time.Until(start.Add(time.Second * time.Duration(i) / time.Duration(*rate))))
		select {
		case pending <- struct{}{}:
		default:
			dropped++
			continue
		}
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			defer func() { <-pending }()
			r := send(client, *endpoint, i)
			mu.Lock()
			counts[r.status]++
			if r.status == http.StatusOK {
				latencies = append(latencies, r.latency)
			}
			mu.Unlock()
		}(i)
	}
	workers.Wait()
	elapsed := time.Since(start).Seconds()
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	var p50, p95, p99 float64
	if n := len(latencies); n > 0 {
		p50 = float64(latencies[(50*n+99)/100-1]) / float64(time.Millisecond)
		p95 = float64(latencies[(95*n+99)/100-1]) / float64(time.Millisecond)
		p99 = float64(latencies[(99*n+99)/100-1]) / float64(time.Millisecond)
	}
	rps := float64(counts[200]) / elapsed
	success := float64(counts[200]) / float64(total)
	record := map[string]any{
		"url": *endpoint, "start_utc": start.UTC(), "rate_target": *rate, "duration_target": duration.String(),
		"elapsed_s": elapsed, "scheduled": total, "statuses": counts, "dropped": dropped, "ok_rps": rps,
		"ok_fraction": success, "p50_ms": p50, "p95_ms": p95, "p99_ms": p99,
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(record)
	if rps < .99*float64(*rate) || success < .99 || p95 >= 50 {
		os.Exit(1)
	}
}

func send(client *http.Client, endpoint string, i int) result {
	rps := 94 + i%13
	if i%97 == 0 {
		rps += 46
	}
	start := time.Now()
	encoded := fmt.Sprintf(`{"timestamp":%q,"cpu":42,"rps":%d}`, start.UTC().Format(time.RFC3339Nano), rps)
	resp, err := client.Post(endpoint, "application/json", bytes.NewBufferString(encoded))
	if err != nil {
		return result{}
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return result{}
	}
	return result{resp.StatusCode, time.Since(start)}
}
