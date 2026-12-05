package synth

import (
	"testing"
	"time"

	"github.com/artem/iot-analytics-service/internal/analytics"
)

func TestGenerateIsDeterministic(t *testing.T) {
	t.Parallel()
	options := Options{Points: 500, Seed: 99, Noise: 4, AnomalyRate: 0.02, Interval: time.Second}
	first := Generate(options)
	second := Generate(options)
	if len(first) != 500 || len(second) != 500 {
		t.Fatalf("lengths = %d and %d", len(first), len(second))
	}
	for i := range first {
		if first[i].Metric.CPU != second[i].Metric.CPU || first[i].Metric.RPS != second[i].Metric.RPS {
			t.Fatalf("sample %d differs", i)
		}
		if first[i].Anomaly != second[i].Anomaly {
			t.Fatalf("label %d differs", i)
		}
	}
}

func TestGenerateDefaultsAndBounds(t *testing.T) {
	t.Parallel()
	samples := Generate(Options{Points: 200, Seed: 1})
	if len(samples) != 200 {
		t.Fatalf("length = %d", len(samples))
	}
	for _, sample := range samples {
		if sample.Metric.CPU < 0 || sample.Metric.CPU > 100 {
			t.Fatalf("cpu out of range: %v", sample.Metric.CPU)
		}
		if sample.Metric.RPS < 0 {
			t.Fatalf("rps out of range: %v", sample.Metric.RPS)
		}
	}
}

func TestEvaluateShortInput(t *testing.T) {
	t.Parallel()
	report := Evaluate(Generate(Options{Points: 5, Seed: 1}), analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	})
	if report.AccuracyCombined != 0 || report.FalsePositiveRate != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if report.Points != 5 || report.Warmup != 10 {
		t.Fatalf("report metadata: %+v", report)
	}
}
