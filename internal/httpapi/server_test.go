package httpapi

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/telemetry"
)

type fakeCache struct {
	snapshot analytics.Snapshot
	hit      bool
	err      error
	pingErr  error
}

func (f *fakeCache) Ping(context.Context) error {
	return f.pingErr
}

func (f *fakeCache) GetLatest(context.Context) (analytics.Snapshot, bool, error) {
	return f.snapshot, f.hit, f.err
}

func newTestServer(t *testing.T, cache Cache) (*Server, *analytics.Engine) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metrics := telemetry.New("test", "test")
	engine := analytics.New(analytics.Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  32,
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	engine.Start(ctx)
	t.Cleanup(func() {
		cancel()
		engine.Wait()
	})
	server := New(Config{
		Addr:              ":0",
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       time.Second,
		WriteTimeout:      time.Second,
		IdleTimeout:       time.Second,
		ShutdownTimeout:   time.Second,
		MaxBodyBytes:      1024,
	}, engine, cache, metrics, logger)
	return server, engine
}

func TestIngestAndAnalyze(t *testing.T) {
	t.Parallel()
	server, engine := newTestServer(t, nil)
	body := fmt.Sprintf(`{"timestamp":%q,"cpu":42,"rps":500}`, time.Now().UTC().Format(time.RFC3339Nano))
	request := httptest.NewRequest(http.MethodPost, "/metrics", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusAccepted, recorder.Body.String())
	}
	waitForSamples(t, engine, 1)

	request = httptest.NewRequest(http.MethodGet, "/analyze", nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), `"samples_processed":1`) {
		t.Fatalf("unexpected analyze response: %s", recorder.Body.String())
	}
}

func TestIngestValidation(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		contentType string
		body        string
		wantStatus  int
	}{
		{
			name:        "wrong content type",
			contentType: "text/plain",
			body:        `{"cpu":42,"rps":500}`,
			wantStatus:  http.StatusUnsupportedMediaType,
		},
		{
			name:        "invalid json",
			contentType: "application/json",
			body:        `{"cpu":`,
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "cpu out of range",
			contentType: "application/json",
			body:        fmt.Sprintf(`{"timestamp":%q,"cpu":101,"rps":500}`, time.Now().UTC().Format(time.RFC3339Nano)),
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "missing rps",
			contentType: "application/json",
			body:        fmt.Sprintf(`{"timestamp":%q,"cpu":42}`, time.Now().UTC().Format(time.RFC3339Nano)),
			wantStatus:  http.StatusBadRequest,
		},
		{
			name:        "trailing object",
			contentType: "application/json",
			body:        fmt.Sprintf(`{"timestamp":%q,"cpu":42,"rps":500}{}`, time.Now().UTC().Format(time.RFC3339Nano)),
			wantStatus:  http.StatusBadRequest,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server, _ := newTestServer(t, nil)
			request := httptest.NewRequest(http.MethodPost, "/metrics", strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			recorder := httptest.NewRecorder()
			server.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, test.wantStatus, recorder.Body.String())
			}
		})
	}
}

func TestIngestBodyTooLarge(t *testing.T) {
	t.Parallel()
	server, _ := newTestServer(t, nil)
	request := httptest.NewRequest(http.MethodPost, "/metrics", strings.NewReader(strings.Repeat("x", 2048)))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusRequestEntityTooLarge)
	}
}

func TestCacheLatest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		cache      Cache
		wantStatus int
	}{
		{
			name: "hit",
			cache: &fakeCache{
				snapshot: analytics.Snapshot{SamplesProcessed: 7},
				hit:      true,
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "miss",
			cache:      &fakeCache{},
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "error",
			cache:      &fakeCache{err: io.ErrUnexpectedEOF},
			wantStatus: http.StatusServiceUnavailable,
		},
		{
			name:       "disabled",
			cache:      nil,
			wantStatus: http.StatusServiceUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server, _ := newTestServer(t, test.cache)
			request := httptest.NewRequest(http.MethodGet, "/api/v1/cache/latest", nil)
			recorder := httptest.NewRecorder()
			server.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", recorder.Code, test.wantStatus, recorder.Body.String())
			}
		})
	}
}

func TestReady(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		cache      Cache
		wantStatus int
	}{
		{
			name:       "ready",
			wantStatus: http.StatusOK,
		},
		{
			name:       "cache failure",
			cache:      &fakeCache{pingErr: io.ErrUnexpectedEOF},
			wantStatus: http.StatusServiceUnavailable,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server, _ := newTestServer(t, test.cache)
			request := httptest.NewRequest(http.MethodGet, "/readyz", nil)
			recorder := httptest.NewRecorder()
			server.Handler().ServeHTTP(recorder, request)
			if recorder.Code != test.wantStatus {
				t.Fatalf("status = %d, want %d", recorder.Code, test.wantStatus)
			}
		})
	}
}

func TestMetricsEndpoint(t *testing.T) {
	t.Parallel()
	server, _ := newTestServer(t, nil)
	request := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "iot_metrics_ingested_total") {
		t.Fatalf("metrics endpoint does not expose service metrics")
	}
}

func TestAlertsWebhook(t *testing.T) {
	t.Parallel()
	server, _ := newTestServer(t, nil)
	body := `{"status":"firing","alerts":[{"status":"firing","labels":{"alertname":"IoTAnomalyBurst"},"annotations":{"summary":"too many anomalies"}}]}`
	request := httptest.NewRequest(http.MethodPost, "/api/v1/alerts", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body = %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
}

func TestRoot(t *testing.T) {
	t.Parallel()
	server, _ := newTestServer(t, nil)
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusOK)
	}
	if !strings.Contains(recorder.Body.String(), "iot-analytics-service") {
		t.Fatalf("unexpected root response: %s", recorder.Body.String())
	}
}

func waitForSamples(t *testing.T, engine *analytics.Engine, count uint64) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for engine.Snapshot().SamplesProcessed < count && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if got := engine.Snapshot().SamplesProcessed; got < count {
		t.Fatalf("processed = %d, want at least %d", got, count)
	}
}
