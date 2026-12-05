package analytics

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/artem/iot-analytics-service/internal/model"
)

var (
	ErrQueueFull = errors.New("analysis queue is full")
	ErrClosed    = errors.New("analysis engine is closed")
)

type Averages struct {
	CPU float64 `json:"cpu"`
	RPS float64 `json:"rps"`
}

type ZScores struct {
	CPU float64 `json:"cpu"`
	RPS float64 `json:"rps"`
}

type Snapshot struct {
	WindowSize       int          `json:"window_size"`
	WindowCount      int          `json:"window_count"`
	MinSamples       int          `json:"min_samples"`
	SamplesProcessed uint64       `json:"samples_processed"`
	AnomaliesTotal   uint64       `json:"anomalies_total"`
	AnomalyRate      float64      `json:"anomaly_rate"`
	Anomaly          bool         `json:"anomaly"`
	AnomalyThreshold float64      `json:"anomaly_threshold"`
	Last             model.Metric `json:"last"`
	RollingAverage   Averages     `json:"rolling_average"`
	Prediction       Averages     `json:"prediction"`
	StdDev           Averages     `json:"stddev"`
	ZScore           ZScores      `json:"zscore"`
	UpdatedAt        time.Time    `json:"updated_at"`
}

type Config struct {
	WindowSize int
	ZThreshold float64
	MinSamples int
	QueueSize  int
}

type ResultHandler func(Snapshot, time.Duration)

type Engine struct {
	cfg       Config
	input     chan model.Metric
	done      chan struct{}
	snapshot  atomic.Pointer[Snapshot]
	onResult  ResultHandler
	window    *window
	last      model.Metric
	hasLast   bool
	processed uint64
	anomalies uint64
	started   atomic.Bool
	stopped   atomic.Bool
	startOnce sync.Once
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

func New(cfg Config, onResult ResultHandler) *Engine {
	cfg = normalizeConfig(cfg)
	engine := &Engine{
		cfg:      cfg,
		input:    make(chan model.Metric, cfg.QueueSize),
		done:     make(chan struct{}),
		onResult: onResult,
		window:   newWindow(cfg.WindowSize),
	}
	initial := Snapshot{
		WindowSize:       cfg.WindowSize,
		MinSamples:       cfg.MinSamples,
		AnomalyThreshold: cfg.ZThreshold,
	}
	engine.snapshot.Store(&initial)
	return engine
}

func normalizeConfig(cfg Config) Config {
	if cfg.WindowSize <= 0 {
		cfg.WindowSize = 50
	}
	if cfg.ZThreshold <= 0 {
		cfg.ZThreshold = 2
	}
	if cfg.MinSamples <= 0 || cfg.MinSamples > cfg.WindowSize {
		cfg.MinSamples = min(10, cfg.WindowSize)
	}
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = 8192
	}
	return cfg
}

func (e *Engine) Start(ctx context.Context) {
	if ctx == nil {
		ctx = context.Background()
	}
	e.startOnce.Do(func() {
		e.started.Store(true)
		e.wg.Add(1)
		go e.run(ctx)
	})
}

func (e *Engine) Wait() {
	e.wg.Wait()
}

func (e *Engine) Ready() bool {
	return e.started.Load() && !e.stopped.Load()
}

func (e *Engine) QueueDepth() int {
	return len(e.input)
}

func (e *Engine) Submit(metric model.Metric) error {
	select {
	case <-e.done:
		return ErrClosed
	default:
	}
	select {
	case e.input <- metric:
		return nil
	case <-e.done:
		return ErrClosed
	default:
		return ErrQueueFull
	}
}

func (e *Engine) Snapshot() Snapshot {
	current := e.snapshot.Load()
	if current == nil {
		return Snapshot{}
	}
	return *current
}

func (e *Engine) run(ctx context.Context) {
	defer e.wg.Done()
	defer e.stop()
	for {
		select {
		case <-ctx.Done():
			e.drain()
			return
		case metric := <-e.input:
			e.handle(metric)
		}
	}
}

func (e *Engine) drain() {
	for {
		select {
		case metric := <-e.input:
			e.handle(metric)
		default:
			return
		}
	}
}

func (e *Engine) handle(metric model.Metric) {
	started := time.Now()
	snapshot := e.process(metric)
	elapsed := time.Since(started)
	e.snapshot.Store(&snapshot)
	if e.onResult != nil {
		e.onResult(snapshot, elapsed)
	}
}

func (e *Engine) stop() {
	e.stopped.Store(true)
	e.stopOnce.Do(func() {
		close(e.done)
	})
}

func (e *Engine) process(metric model.Metric) Snapshot {
	baseline := e.window.stats()
	deltaBaseline := e.window.deltaStats()
	deltaCPU := 0.0
	deltaRPS := 0.0
	if e.hasLast {
		deltaCPU = metric.CPU - e.last.CPU
		deltaRPS = metric.RPS - e.last.RPS
	}
	zCPU := zScore(deltaCPU, deltaBaseline.cpuMean, deltaBaseline.cpuStd, e.cfg.ZThreshold)
	zRPS := zScore(deltaRPS, deltaBaseline.rpsMean, deltaBaseline.rpsStd, e.cfg.ZThreshold)
	if baseline.count < e.cfg.MinSamples || deltaBaseline.count < e.cfg.MinSamples {
		zCPU = 0
		zRPS = 0
	}
	rpsAnomaly := math.Abs(zRPS) > e.cfg.ZThreshold
	cpuAnomaly := math.Abs(zCPU) > e.cfg.ZThreshold
	extreme := math.Abs(zRPS) > e.cfg.ZThreshold*2 || math.Abs(zCPU) > e.cfg.ZThreshold*2
	anomaly := e.hasLast && baseline.count >= e.cfg.MinSamples && deltaBaseline.count >= e.cfg.MinSamples &&
		((rpsAnomaly && cpuAnomaly) || extreme)

	e.window.add(metric)
	if e.hasLast {
		e.window.addDelta(deltaCPU, deltaRPS)
	}
	e.last = metric
	e.hasLast = true
	e.processed++
	if anomaly {
		e.anomalies++
	}
	current := e.window.stats()
	anomalyRate := 0.0
	if e.processed > 0 {
		anomalyRate = float64(e.anomalies) / float64(e.processed)
	}
	return Snapshot{
		WindowSize:       e.cfg.WindowSize,
		WindowCount:      current.count,
		MinSamples:       e.cfg.MinSamples,
		SamplesProcessed: e.processed,
		AnomaliesTotal:   e.anomalies,
		AnomalyRate:      anomalyRate,
		Anomaly:          anomaly,
		AnomalyThreshold: e.cfg.ZThreshold,
		Last:             metric,
		RollingAverage:   Averages{CPU: current.cpuMean, RPS: current.rpsMean},
		Prediction:       Averages{CPU: current.cpuMean, RPS: current.rpsMean},
		StdDev:           Averages{CPU: current.cpuStd, RPS: current.rpsStd},
		ZScore:           ZScores{CPU: zCPU, RPS: zRPS},
		UpdatedAt:        time.Now().UTC(),
	}
}

func zScore(value, mean, std, threshold float64) float64 {
	if math.IsNaN(value) || math.IsNaN(mean) || math.IsNaN(std) {
		return 0
	}
	if std < 1e-9 {
		if math.Abs(value-mean) < 1e-9 {
			return 0
		}
		return math.Copysign(threshold*2, value-mean)
	}
	return (value - mean) / std
}

func Evaluate(metrics []model.Metric, cfg Config) []Snapshot {
	cfg = normalizeConfig(cfg)
	engine := New(cfg, nil)
	snapshots := make([]Snapshot, 0, len(metrics))
	for _, metric := range metrics {
		snapshots = append(snapshots, engine.process(metric))
	}
	return snapshots
}
