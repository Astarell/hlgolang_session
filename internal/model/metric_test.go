package model

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"
)

func TestMetricUnmarshal(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		payload   string
		wantCPU   float64
		wantRPS   float64
		wantTime  time.Time
		wantError bool
	}{
		{
			name:     "rfc3339",
			payload:  `{"timestamp":"2026-01-02T03:04:05Z","cpu":42.5,"rps":1000}`,
			wantCPU:  42.5,
			wantRPS:  1000,
			wantTime: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		},
		{
			name:     "unix seconds",
			payload:  `{"timestamp":1767323045,"cpu":42.5,"rps":1000}`,
			wantCPU:  42.5,
			wantRPS:  1000,
			wantTime: time.Unix(1767323045, 0).UTC(),
		},
		{
			name:     "unix milliseconds",
			payload:  `{"timestamp":1767323045000,"cpu":42.5,"rps":1000}`,
			wantCPU:  42.5,
			wantRPS:  1000,
			wantTime: time.UnixMilli(1767323045000).UTC(),
		},
		{
			name:     "numeric string",
			payload:  `{"timestamp":"1767323045","cpu":42.5,"rps":1000}`,
			wantCPU:  42.5,
			wantRPS:  1000,
			wantTime: time.Unix(1767323045, 0).UTC(),
		},
		{
			name:      "missing cpu",
			payload:   `{"timestamp":"2026-01-02T03:04:05Z","rps":1000}`,
			wantError: true,
		},
		{
			name:      "missing rps",
			payload:   `{"timestamp":"2026-01-02T03:04:05Z","cpu":42.5}`,
			wantError: true,
		},
		{
			name:      "invalid timestamp",
			payload:   `{"timestamp":"not-a-time","cpu":42.5,"rps":1000}`,
			wantError: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var metric Metric
			err := json.Unmarshal([]byte(test.payload), &metric)
			if test.wantError {
				if err == nil {
					t.Fatal("expected an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if metric.CPU != test.wantCPU || metric.RPS != test.wantRPS {
				t.Fatalf("metric = %+v, want cpu=%v rps=%v", metric, test.wantCPU, test.wantRPS)
			}
			if !metric.Timestamp.Equal(test.wantTime) {
				t.Fatalf("timestamp = %v, want %v", metric.Timestamp, test.wantTime)
			}
		})
	}
}

func TestMetricValidate(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	tests := []struct {
		name      string
		metric    Metric
		wantError error
	}{
		{
			name:   "valid",
			metric: Metric{Timestamp: now, CPU: 50, RPS: 500},
		},
		{
			name:      "negative cpu",
			metric:    Metric{Timestamp: now, CPU: -1, RPS: 500},
			wantError: ErrCPU,
		},
		{
			name:      "cpu too high",
			metric:    Metric{Timestamp: now, CPU: 101, RPS: 500},
			wantError: ErrCPU,
		},
		{
			name:      "negative rps",
			metric:    Metric{Timestamp: now, CPU: 50, RPS: -1},
			wantError: ErrRPS,
		},
		{
			name:      "future timestamp",
			metric:    Metric{Timestamp: now.Add(10 * time.Minute), CPU: 50, RPS: 500},
			wantError: ErrTimestampFuture,
		},
		{
			name:      "stale timestamp",
			metric:    Metric{Timestamp: now.Add(-25 * time.Hour), CPU: 50, RPS: 500},
			wantError: ErrTimestampStale,
		},
		{
			name:      "nan cpu",
			metric:    Metric{Timestamp: now, CPU: math.NaN(), RPS: 500},
			wantError: ErrCPU,
		},
		{
			name:      "long device id",
			metric:    Metric{Timestamp: now, CPU: 50, RPS: 500, DeviceID: string(make([]byte, 129))},
			wantError: ErrDeviceID,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := test.metric.Validate(now)
			if test.wantError == nil {
				if err != nil {
					t.Fatalf("validate: %v", err)
				}
				return
			}
			if !errors.Is(err, test.wantError) {
				t.Fatalf("validate = %v, want %v", err, test.wantError)
			}
		})
	}
}

func TestMetricNormalize(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	metric := Metric{CPU: 10, RPS: 20}
	normalized := metric.Normalize(now)
	if !normalized.Timestamp.Equal(now) {
		t.Fatalf("timestamp = %v, want %v", normalized.Timestamp, now)
	}
	explicit := Metric{Timestamp: now.Add(-time.Hour), CPU: 10, RPS: 20}
	normalized = explicit.Normalize(now)
	if !normalized.Timestamp.Equal(explicit.Timestamp) {
		t.Fatalf("timestamp = %v, want %v", normalized.Timestamp, explicit.Timestamp)
	}
}
