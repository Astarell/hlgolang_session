package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/synth"
)

func main() {
	points := flag.Int("points", 10_000, "number of synthetic samples")
	seed := flag.Uint64("seed", 42, "deterministic random seed")
	noise := flag.Float64("noise", 4, "standard deviation of synthetic noise")
	anomalyRate := flag.Float64("anomaly-rate", 0.01, "share of injected anomalies")
	output := flag.String("output", "", "optional JSON report path")
	flag.Parse()

	samples := synth.Generate(synth.Options{
		Points:      *points,
		Seed:        *seed,
		Noise:       *noise,
		AnomalyRate: *anomalyRate,
	})
	report := synth.Evaluate(samples, analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	})
	payload, err := json.MarshalIndent(report, "", "  ")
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
}
