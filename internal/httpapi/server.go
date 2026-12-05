package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/pprof"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/model"
	"github.com/artem/iot-analytics-service/internal/telemetry"
)

type Cache interface {
	Ping(context.Context) error
	GetLatest(context.Context) (analytics.Snapshot, bool, error)
}

type Config struct {
	Addr              string
	PprofAddr         string
	EnablePprof       bool
	ReadHeaderTimeout time.Duration
	ReadTimeout       time.Duration
	WriteTimeout      time.Duration
	IdleTimeout       time.Duration
	ShutdownTimeout   time.Duration
	MaxBodyBytes      int64
}

type Server struct {
	cfg     Config
	engine  *analytics.Engine
	cache   Cache
	metrics *telemetry.Metrics
	logger  *slog.Logger
	handler http.Handler
}

type ingestResponse struct {
	Status     string `json:"status"`
	QueueDepth int    `json:"queue_depth"`
}

type errorResponse struct {
	Error string `json:"error"`
}

type statusRecorder struct {
	http.ResponseWriter
	status  int
	written bool
}

type alertmanagerWebhook struct {
	Status string `json:"status"`
	Alerts []struct {
		Status      string            `json:"status"`
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
	} `json:"alerts"`
}

func New(cfg Config, engine *analytics.Engine, cache Cache, metrics *telemetry.Metrics, logger *slog.Logger) *Server {
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 64 << 10
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 10 * time.Second
	}
	server := &Server{
		cfg:     cfg,
		engine:  engine,
		cache:   cache,
		metrics: metrics,
		logger:  logger,
	}
	server.handler = server.buildHandler()
	return server
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

func (s *Server) Run(ctx context.Context) error {
	httpServer := &http.Server{
		Addr:              s.cfg.Addr,
		Handler:           s.handler,
		ReadHeaderTimeout: s.cfg.ReadHeaderTimeout,
		ReadTimeout:       s.cfg.ReadTimeout,
		WriteTimeout:      s.cfg.WriteTimeout,
		IdleTimeout:       s.cfg.IdleTimeout,
	}
	errCh := make(chan error, 2)
	go func() {
		err := httpServer.ListenAndServe()
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var pprofServer *http.Server
	if s.cfg.EnablePprof {
		pprofServer = &http.Server{
			Addr:              s.cfg.PprofAddr,
			Handler:           pprofHandler(),
			ReadHeaderTimeout: 5 * time.Second,
		}
		go func() {
			err := pprofServer.ListenAndServe()
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}

	select {
	case err := <-errCh:
		_ = s.shutdown(httpServer, pprofServer)
		return err
	case <-ctx.Done():
		return s.shutdown(httpServer, pprofServer)
	}
}

func (s *Server) shutdown(httpServer, pprofServer *http.Server) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()
	var shutdownErrors []error
	if err := httpServer.Shutdown(ctx); err != nil {
		shutdownErrors = append(shutdownErrors, err)
	}
	if pprofServer != nil {
		if err := pprofServer.Shutdown(ctx); err != nil {
			shutdownErrors = append(shutdownErrors, err)
		}
	}
	return errors.Join(shutdownErrors...)
}

func (s *Server) buildHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(s.metrics.Registry, promhttp.HandlerOpts{EnableOpenMetrics: true}))
	mux.HandleFunc("POST /metrics", s.handleIngest)
	mux.HandleFunc("GET /analyze", s.handleAnalyze)
	mux.HandleFunc("GET /api/v1/analyze", s.handleAnalyze)
	mux.HandleFunc("GET /api/v1/stats", s.handleAnalyze)
	mux.HandleFunc("GET /api/v1/cache/latest", s.handleCacheLatest)
	mux.HandleFunc("POST /api/v1/alerts", s.handleAlerts)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleReady)
	mux.HandleFunc("GET /{$}", s.handleRoot)
	return s.instrument(s.recoverPanic(s.securityHeaders(mux)))
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request) {
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "application/json") {
		s.metrics.IncRejected("unsupported_media_type")
		writeError(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return
	}

	if r.ContentLength > s.cfg.MaxBodyBytes {
		s.metrics.IncRejected("body_too_large")
		writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, s.cfg.MaxBodyBytes))
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			s.metrics.IncRejected("body_too_large")
			writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
			return
		}
		s.metrics.IncRejected("invalid_json")
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	var metric model.Metric
	if err := decoder.Decode(&metric); err != nil {
		s.metrics.IncRejected("invalid_json")
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		s.metrics.IncRejected("invalid_json")
		writeError(w, http.StatusBadRequest, "payload must contain a single JSON object")
		return
	}

	now := time.Now().UTC()
	metric = metric.Normalize(now)
	if err := metric.Validate(now); err != nil {
		s.metrics.IncRejected("validation")
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.engine.Submit(metric); err != nil {
		switch {
		case errors.Is(err, analytics.ErrQueueFull):
			s.metrics.IncRejected("queue_full")
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusServiceUnavailable, "analysis queue is full")
		case errors.Is(err, analytics.ErrClosed):
			s.metrics.IncRejected("closed")
			writeError(w, http.StatusServiceUnavailable, "service is shutting down")
		default:
			s.metrics.IncRejected("internal")
			writeError(w, http.StatusInternalServerError, "internal server error")
		}
		return
	}

	s.metrics.MetricsIngested.Inc()
	depth := s.engine.QueueDepth()
	s.metrics.QueueDepth.Set(float64(depth))
	writeJSON(w, http.StatusAccepted, ingestResponse{Status: "accepted", QueueDepth: depth})
}

func (s *Server) handleAnalyze(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleCacheLatest(w http.ResponseWriter, r *http.Request) {
	if s.cache == nil {
		writeError(w, http.StatusServiceUnavailable, "cache is disabled")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 750*time.Millisecond)
	defer cancel()
	snapshot, hit, err := s.cache.GetLatest(ctx)
	s.metrics.CacheRead(hit, err)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "cache is unavailable")
		return
	}
	if !hit {
		writeError(w, http.StatusNotFound, "cache is empty")
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	var payload alertmanagerWebhook
	if err := decoder.Decode(&payload); err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert payload")
		return
	}
	for _, alert := range payload.Alerts {
		alertName := alert.Labels["alertname"]
		if alertName == "" {
			alertName = "unknown"
		}
		status := alert.Status
		if status == "" {
			status = payload.Status
		}
		s.metrics.AlertReceived(alertName, status)
		s.logger.WarnContext(
			r.Context(),
			"alertmanager notification",
			"alertname",
			alertName,
			"status",
			status,
			"summary",
			alert.Annotations["summary"],
		)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "received"})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if !s.engine.Ready() {
		writeError(w, http.StatusServiceUnavailable, "analysis engine is not ready")
		return
	}
	if s.cache != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 750*time.Millisecond)
		defer cancel()
		if err := s.cache.Ping(ctx); err != nil {
			writeError(w, http.StatusServiceUnavailable, "cache is not ready")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"service": "iot-analytics-service",
		"status":  "ok",
	})
}

func (s *Server) instrument(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		s.metrics.HTTPInFlight.Inc()
		defer s.metrics.HTTPInFlight.Dec()
		next.ServeHTTP(recorder, r)
		route := r.Pattern
		if route == "" {
			route = "unmatched"
		}
		duration := time.Since(started)
		s.metrics.ObserveHTTP(r.Method, route, recorder.status, duration)
		attributes := []any{
			"method", r.Method,
			"route", route,
			"status", recorder.status,
			"duration_ms", float64(duration.Microseconds()) / 1000,
		}
		switch {
		case recorder.status >= 500:
			s.logger.ErrorContext(r.Context(), "http request failed", attributes...)
		case recorder.status >= 400:
			s.logger.WarnContext(r.Context(), "http request rejected", attributes...)
		default:
			s.logger.DebugContext(r.Context(), "http request", attributes...)
		}
	})
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				s.logger.ErrorContext(r.Context(), "panic recovered", "panic", fmt.Sprint(recovered))
				writeError(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.written {
		return
	}
	r.written = true
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	if !r.written {
		r.WriteHeader(http.StatusOK)
	}
	return r.ResponseWriter.Write(body)
}

func (r *statusRecorder) Flush() {
	if flusher, ok := r.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorResponse{Error: message})
}

func pprofHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}
