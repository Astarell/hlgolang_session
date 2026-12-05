package cache

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/telemetry"
)

func newTestStore(t *testing.T) (*Store, *miniredis.Miniredis) {
	t.Helper()
	server := miniredis.RunT(t)
	store := NewStore(Config{
		Addr:         server.Addr(),
		TTL:          time.Minute,
		Prefix:       "test",
		DialTimeout:  time.Second,
		ReadTimeout:  time.Second,
		WriteTimeout: time.Second,
	}, telemetry.New("test", "test"))
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store, server
}

func TestStoreLatestRoundTrip(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t)
	ctx := context.Background()
	if err := store.Ping(ctx); err != nil {
		t.Fatalf("ping: %v", err)
	}
	if _, hit, err := store.GetLatest(ctx); err != nil || hit {
		t.Fatalf("empty cache = hit %v err %v", hit, err)
	}
	snapshot := analytics.Snapshot{SamplesProcessed: 42, Anomaly: true}
	if err := store.SetLatest(ctx, snapshot); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, hit, err := store.GetLatest(ctx)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if !hit || got.SamplesProcessed != 42 || !got.Anomaly {
		t.Fatalf("got %+v hit %v", got, hit)
	}
}

func TestStoreHistoryTrim(t *testing.T) {
	t.Parallel()
	store, server := newTestStore(t)
	ctx := context.Background()
	for i := 0; i < historyLimit+20; i++ {
		if err := store.SetLatest(ctx, analytics.Snapshot{SamplesProcessed: uint64(i)}); err != nil {
			t.Fatalf("set %d: %v", i, err)
		}
	}
	history, err := store.GetHistory(ctx, 0)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != historyLimit {
		t.Fatalf("history length = %d, want %d", len(history), historyLimit)
	}
	if history[0].SamplesProcessed != uint64(historyLimit+19) {
		t.Fatalf("newest sample = %d", history[0].SamplesProcessed)
	}
	limited, err := store.GetHistory(ctx, 10)
	if err != nil {
		t.Fatalf("limited history: %v", err)
	}
	if len(limited) != 10 {
		t.Fatalf("limited history length = %d", len(limited))
	}
	server.FastForward(2 * time.Minute)
	if _, hit, err := store.GetLatest(ctx); err != nil || hit {
		t.Fatalf("expired cache = hit %v err %v", hit, err)
	}
}

func TestWriterCoalescesAndFlushes(t *testing.T) {
	t.Parallel()
	store, _ := newTestStore(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	writer := NewWriter(store, 20*time.Millisecond, telemetry.New("test", "test"), logger)
	ctx, cancel := context.WithCancel(context.Background())
	writer.Start(ctx)
	for i := 0; i < 100; i++ {
		writer.Publish(analytics.Snapshot{SamplesProcessed: uint64(i + 1)})
	}
	deadline := time.Now().Add(2 * time.Second)
	var latest analytics.Snapshot
	var hit bool
	for time.Now().Before(deadline) {
		snapshot, found, err := store.GetLatest(context.Background())
		if err != nil {
			t.Fatalf("get: %v", err)
		}
		if found {
			latest = snapshot
			hit = true
			if latest.SamplesProcessed == 100 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !hit || latest.SamplesProcessed != 100 {
		t.Fatalf("writer did not flush the latest snapshot, got %+v hit %v", latest, hit)
	}
	cancel()
	writer.Wait()
}
