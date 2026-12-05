package analytics_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/model"
	"github.com/artem/iot-analytics-service/internal/synth"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestSyntheticAccuracyAndFalsePositive(t *testing.T) {
	t.Parallel()
	samples := synth.Generate(synth.Options{
		Points:      10_000,
		Seed:        42,
		Noise:       4,
		AnomalyRate: 0.01,
	})
	report := synth.Evaluate(samples, analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	})
	if report.AccuracyCombined < 0.70 {
		t.Fatalf("accuracy = %.4f, want >= 0.70", report.AccuracyCombined)
	}
	if report.FalsePositiveRate >= 0.10 {
		t.Fatalf("false positive rate = %.4f, want < 0.10", report.FalsePositiveRate)
	}
	if report.Recall < 0.90 {
		t.Fatalf("recall = %.4f, want >= 0.90", report.Recall)
	}
}

func TestEvaluateDetectsSpike(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	metrics := make([]model.Metric, 0, 80)
	for i := 0; i < 60; i++ {
		metrics = append(metrics, model.Metric{
			Timestamp: now.Add(time.Duration(i) * time.Second),
			CPU:       50 + float64(i%3),
			RPS:       500 + float64(i%3),
			DeviceID:  "spike-test",
		})
	}
	metrics = append(metrics, model.Metric{
		Timestamp: now.Add(60 * time.Second),
		CPU:       99,
		RPS:       2500,
		DeviceID:  "spike-test",
	})
	snapshots := analytics.Evaluate(metrics, analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	})
	if !snapshots[len(snapshots)-1].Anomaly {
		t.Fatal("expected the injected spike to be detected")
	}
}

func TestEngineLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	engine := analytics.New(analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  32,
	}, nil)
	engine.Start(ctx)
	if !engine.Ready() {
		t.Fatal("engine must be ready after start")
	}
	now := time.Now().UTC()
	for i := 0; i < 10; i++ {
		err := engine.Submit(model.Metric{
			Timestamp: now,
			CPU:       40,
			RPS:       400,
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for engine.Snapshot().SamplesProcessed < 10 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := engine.Snapshot().SamplesProcessed; got != 10 {
		t.Fatalf("processed = %d, want 10", got)
	}
	cancel()
	engine.Wait()
	if engine.Ready() {
		t.Fatal("engine must not be ready after shutdown")
	}
	if err := engine.Submit(model.Metric{Timestamp: now, CPU: 40, RPS: 400}); !errors.Is(err, analytics.ErrClosed) {
		t.Fatalf("submit after shutdown = %v, want %v", err, analytics.ErrClosed)
	}
}

func TestEngineQueueFull(t *testing.T) {
	engine := analytics.New(analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	}, nil)
	metric := model.Metric{Timestamp: time.Now().UTC(), CPU: 40, RPS: 400}
	if err := engine.Submit(metric); err != nil {
		t.Fatalf("first submit: %v", err)
	}
	if err := engine.Submit(metric); !errors.Is(err, analytics.ErrQueueFull) {
		t.Fatalf("second submit = %v, want %v", err, analytics.ErrQueueFull)
	}
}

func BenchmarkEvaluate(b *testing.B) {
	now := time.Now().UTC()
	metrics := make([]model.Metric, 50)
	for i := range metrics {
		metrics[i] = model.Metric{
			Timestamp: now.Add(time.Duration(i) * time.Second),
			CPU:       50 + float64(i%5),
			RPS:       500 + float64(i%10),
		}
	}
	cfg := analytics.Config{WindowSize: 50, ZThreshold: 2, MinSamples: 10, QueueSize: 1}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		analytics.Evaluate(metrics, cfg)
	}
}
