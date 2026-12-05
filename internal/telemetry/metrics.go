package telemetry

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/artem/iot-analytics-service/internal/analytics"
)

type Metrics struct {
	Registry          *prometheus.Registry
	HTTPRequests      *prometheus.CounterVec
	HTTPDuration      *prometheus.HistogramVec
	HTTPInFlight      prometheus.Gauge
	MetricsIngested   prometheus.Counter
	MetricsRejected   *prometheus.CounterVec
	Anomalies         prometheus.Counter
	AnomalyRate       prometheus.Gauge
	RollingAverageCPU prometheus.Gauge
	RollingAverageRPS prometheus.Gauge
	ZScoreCPU         prometheus.Gauge
	ZScoreRPS         prometheus.Gauge
	WindowSamples     prometheus.Gauge
	QueueDepth        prometheus.Gauge
	AnalysisDuration  prometheus.Histogram
	RedisOperations   *prometheus.CounterVec
	CacheReads        *prometheus.CounterVec
	AlertsReceived    *prometheus.CounterVec
	LastSample        prometheus.Gauge
}

func New(version, commit string) *Metrics {
	registry := prometheus.NewRegistry()
	registry.MustRegister(collectors.NewGoCollector())
	registry.MustRegister(collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
	factory := promauto.With(registry)

	metrics := &Metrics{
		Registry: registry,
		HTTPRequests: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "iot",
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests by method, route, and status.",
		}, []string{"method", "route", "status"}),
		HTTPDuration: factory.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: "iot",
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency.",
			Buckets:   []float64{0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"method", "route"}),
		HTTPInFlight: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Subsystem: "http",
			Name:      "in_flight_requests",
			Help:      "Current number of in-flight HTTP requests.",
		}),
		MetricsIngested: factory.NewCounter(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "metrics_ingested_total",
			Help:      "Total number of accepted metrics.",
		}),
		MetricsRejected: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "metrics_rejected_total",
			Help:      "Total number of rejected metrics by reason.",
		}, []string{"reason"}),
		Anomalies: factory.NewCounter(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "anomalies_total",
			Help:      "Total number of detected anomalies.",
		}),
		AnomalyRate: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "anomaly_rate",
			Help:      "Share of processed samples detected as anomalies.",
		}),
		RollingAverageCPU: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "rolling_average_cpu",
			Help:      "Rolling average CPU over the active window.",
		}),
		RollingAverageRPS: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "rolling_average_rps",
			Help:      "Rolling average RPS over the active window.",
		}),
		ZScoreCPU: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "zscore_cpu",
			Help:      "Current CPU z-score against the active window.",
		}),
		ZScoreRPS: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "zscore_rps",
			Help:      "Current RPS z-score against the active window.",
		}),
		WindowSamples: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "window_samples",
			Help:      "Number of samples in the active window.",
		}),
		QueueDepth: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "analysis_queue_depth",
			Help:      "Current depth of the analytics input queue.",
		}),
		AnalysisDuration: factory.NewHistogram(prometheus.HistogramOpts{
			Namespace: "iot",
			Name:      "analysis_duration_seconds",
			Help:      "Time spent processing one metric sample.",
			Buckets:   []float64{0.000001, 0.000005, 0.00001, 0.00005, 0.0001, 0.0005, 0.001},
		}),
		RedisOperations: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "redis_operations_total",
			Help:      "Redis operations by operation and result.",
		}, []string{"operation", "result"}),
		CacheReads: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "cache_reads_total",
			Help:      "Cache reads by result.",
		}, []string{"result"}),
		AlertsReceived: factory.NewCounterVec(prometheus.CounterOpts{
			Namespace: "iot",
			Name:      "alerts_received_total",
			Help:      "Alertmanager webhook notifications by alert name and status.",
		}, []string{"alertname", "status"}),
		LastSample: factory.NewGauge(prometheus.GaugeOpts{
			Namespace: "iot",
			Name:      "last_sample_timestamp_seconds",
			Help:      "Timestamp of the most recently processed sample.",
		}),
	}

	factory.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "iot",
		Name:      "build_info",
		Help:      "Build information.",
	}, []string{"version", "commit"}).WithLabelValues(version, commit).Set(1)

	return metrics
}

func (m *Metrics) ObserveHTTP(method, route string, status int, duration time.Duration) {
	m.HTTPRequests.WithLabelValues(method, route, strconv.Itoa(status)).Inc()
	m.HTTPDuration.WithLabelValues(method, route).Observe(duration.Seconds())
}

func (m *Metrics) ObserveAnalysis(snapshot analytics.Snapshot, duration time.Duration) {
	if snapshot.Anomaly {
		m.Anomalies.Inc()
	}
	m.AnomalyRate.Set(snapshot.AnomalyRate)
	m.RollingAverageCPU.Set(snapshot.RollingAverage.CPU)
	m.RollingAverageRPS.Set(snapshot.RollingAverage.RPS)
	m.ZScoreCPU.Set(snapshot.ZScore.CPU)
	m.ZScoreRPS.Set(snapshot.ZScore.RPS)
	m.WindowSamples.Set(float64(snapshot.WindowCount))
	m.AnalysisDuration.Observe(duration.Seconds())
	if !snapshot.Last.Timestamp.IsZero() {
		m.LastSample.Set(float64(snapshot.Last.Timestamp.UnixNano()) / 1e9)
	}
}

func (m *Metrics) IncRejected(reason string) {
	m.MetricsRejected.WithLabelValues(reason).Inc()
}

func (m *Metrics) CacheRead(hit bool, err error) {
	switch {
	case err != nil:
		m.CacheReads.WithLabelValues("error").Inc()
	case hit:
		m.CacheReads.WithLabelValues("hit").Inc()
	default:
		m.CacheReads.WithLabelValues("miss").Inc()
	}
}

func (m *Metrics) CacheOperation(operation string, err error) {
	result := "ok"
	if err != nil {
		result = "error"
	}
	m.RedisOperations.WithLabelValues(operation, result).Inc()
}

func (m *Metrics) AlertReceived(alertname, status string) {
	m.AlertsReceived.WithLabelValues(alertname, status).Inc()
}
