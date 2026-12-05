package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"sync"
	"syscall"
	"time"
)

type metricPayload struct {
	Timestamp string  `json:"timestamp"`
	CPU       float64 `json:"cpu"`
	RPS       float64 `json:"rps"`
	DeviceID  string  `json:"device_id"`
}

type workerResult struct {
	latencies []time.Duration
	statuses  map[int]int
	errors    int
}

type latencySummary struct {
	MinMS float64 `json:"min_ms"`
	P50MS float64 `json:"p50_ms"`
	P95MS float64 `json:"p95_ms"`
	P99MS float64 `json:"p99_ms"`
	MaxMS float64 `json:"max_ms"`
}

type summary struct {
	Target        string         `json:"target"`
	RequestedRate int            `json:"requested_rate"`
	Workers       int            `json:"workers"`
	Duration      float64        `json:"duration_seconds"`
	Requests      int            `json:"requests"`
	Success       int            `json:"success"`
	Errors        int            `json:"errors"`
	ErrorRate     float64        `json:"error_rate"`
	AchievedRPS   float64        `json:"achieved_rps"`
	Latency       latencySummary `json:"latency"`
	StatusCodes   map[int]int    `json:"status_codes"`
}

func main() {
	target := flag.String("url", "http://127.0.0.1:18080/metrics", "target URL")
	rate := flag.Int("rate", 1000, "target requests per second")
	duration := flag.Duration("duration", time.Minute, "load test duration")
	workers := flag.Int("workers", 64, "number of concurrent workers")
	requestTimeout := flag.Duration("timeout", 2*time.Second, "per-request timeout")
	hostHeader := flag.String("host-header", "", "optional Host header")
	anomalyRate := flag.Float64("anomaly-rate", 0.01, "share of synthetic anomalies")
	seed := flag.Uint64("seed", 42, "deterministic random seed")
	output := flag.String("output", "", "optional JSON result path")
	flag.Parse()

	if *rate <= 0 || *workers <= 0 || *duration <= 0 {
		fmt.Fprintln(os.Stderr, "rate, workers, and duration must be positive")
		os.Exit(2)
	}

	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, *duration)
	defer cancel()

	transport := &http.Transport{
		MaxIdleConns:        *workers * 4,
		MaxIdleConnsPerHost: *workers * 2,
		MaxConnsPerHost:     *workers * 2,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  true,
		ForceAttemptHTTP2:   false,
	}
	client := &http.Client{Transport: transport, Timeout: *requestTimeout}
	defer client.CloseIdleConnections()

	tokens := make(chan struct{}, *workers*2)
	go produceTokens(ctx, *rate, tokens)

	results := make(chan workerResult, *workers)
	var waitGroup sync.WaitGroup
	started := time.Now()
	for workerID := 0; workerID < *workers; workerID++ {
		waitGroup.Add(1)
		go func(id int) {
			defer waitGroup.Done()
			results <- runWorker(ctx, client, *target, *hostHeader, *anomalyRate, *seed+uint64(id)*7919, tokens)
		}(workerID)
	}
	waitGroup.Wait()
	close(results)
	elapsed := time.Since(started)

	combined := summary{
		Target:        *target,
		RequestedRate: *rate,
		Workers:       *workers,
		Duration:      elapsed.Seconds(),
		StatusCodes:   map[int]int{},
	}
	var latencies []time.Duration
	for result := range results {
		combined.Requests += len(result.latencies) + result.errors
		combined.Errors += result.errors
		latencies = append(latencies, result.latencies...)
		for status, count := range result.statuses {
			combined.StatusCodes[status] += count
		}
	}
	combined.Success = len(latencies)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	combined.Latency = summarizeLatency(latencies)
	if combined.Requests > 0 {
		combined.ErrorRate = float64(combined.Errors) / float64(combined.Requests)
	}
	if combined.Duration > 0 {
		combined.AchievedRPS = float64(combined.Requests) / combined.Duration
	}

	payload, err := json.MarshalIndent(combined, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(string(payload))
	if *output != "" {
		if err := os.WriteFile(*output, append(payload, '\n'), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if combined.Requests == 0 || combined.ErrorRate > 0.05 {
		os.Exit(1)
	}
}

func produceTokens(ctx context.Context, rate int, tokens chan<- struct{}) {
	defer close(tokens)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	carry := 0.0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			carry += float64(rate) / 100
			count := int(carry)
			carry -= float64(count)
			for i := 0; i < count; i++ {
				select {
				case tokens <- struct{}{}:
				default:
				}
			}
		}
	}
}

func runWorker(
	ctx context.Context,
	client *http.Client,
	target string,
	hostHeader string,
	anomalyRate float64,
	seed uint64,
	tokens <-chan struct{},
) workerResult {
	result := workerResult{statuses: map[int]int{}}
	rng := rand.New(rand.NewPCG(seed, seed^0x517cc1b727220a95))
	sequence := 0
	for range tokens {
		if ctx.Err() != nil {
			return result
		}
		payload := makePayload(rng, sequence, anomalyRate)
		sequence++
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(payload))
		if err != nil {
			result.errors++
			continue
		}
		request.Header.Set("Content-Type", "application/json")
		if hostHeader != "" {
			request.Host = hostHeader
		}
		started := time.Now()
		response, err := client.Do(request)
		latency := time.Since(started)
		if err != nil {
			result.errors++
			continue
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
		result.latencies = append(result.latencies, latency)
		result.statuses[response.StatusCode]++
	}
	return result
}

func makePayload(rng *rand.Rand, sequence int, anomalyRate float64) []byte {
	rps := 500 + 40*math.Sin(float64(sequence)/25) + 12*math.Sin(float64(sequence)/7) + rng.NormFloat64()*8
	cpu := 45 + rps*0.04 + rng.NormFloat64()*2
	if rng.Float64() < anomalyRate {
		rps += 180 + rng.Float64()*120
		cpu += 20 + rng.Float64()*10
	}
	rps = math.Max(0, rps)
	cpu = math.Min(100, math.Max(0, cpu))
	payload, _ := json.Marshal(metricPayload{
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		CPU:       cpu,
		RPS:       rps,
		DeviceID:  "loadgen",
	})
	return payload
}

func summarizeLatency(latencies []time.Duration) latencySummary {
	if len(latencies) == 0 {
		return latencySummary{}
	}
	percentile := func(value float64) float64 {
		index := int(math.Ceil(value*float64(len(latencies)))) - 1
		if index < 0 {
			index = 0
		}
		if index >= len(latencies) {
			index = len(latencies) - 1
		}
		return float64(latencies[index].Microseconds()) / 1000
	}
	return latencySummary{
		MinMS: float64(latencies[0].Microseconds()) / 1000,
		P50MS: percentile(0.50),
		P95MS: percentile(0.95),
		P99MS: percentile(0.99),
		MaxMS: float64(latencies[len(latencies)-1].Microseconds()) / 1000,
	}
}
