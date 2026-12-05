package cache

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/telemetry"
)

const historyLimit = 500

type Config struct {
	Addr         string
	Password     string
	DB           int
	TTL          time.Duration
	Prefix       string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

type Store struct {
	client  *redis.Client
	ttl     time.Duration
	prefix  string
	metrics *telemetry.Metrics
}

func NewStore(cfg Config, metrics *telemetry.Metrics) *Store {
	prefix := cfg.Prefix
	if prefix == "" {
		prefix = "iot"
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	client := redis.NewClient(&redis.Options{
		Addr:         cfg.Addr,
		Password:     cfg.Password,
		DB:           cfg.DB,
		DialTimeout:  cfg.DialTimeout,
		ReadTimeout:  cfg.ReadTimeout,
		WriteTimeout: cfg.WriteTimeout,
		PoolSize:     32,
		MinIdleConns: 4,
		MaxRetries:   2,
	})
	return &Store{
		client:  client,
		ttl:     ttl,
		prefix:  prefix,
		metrics: metrics,
	}
}

func (s *Store) Ping(ctx context.Context) error {
	err := s.client.Ping(ctx).Err()
	s.metrics.CacheOperation("ping", err)
	return err
}

func (s *Store) SetLatest(ctx context.Context, snapshot analytics.Snapshot) error {
	payload, err := json.Marshal(snapshot)
	if err != nil {
		s.metrics.CacheOperation("set_latest", err)
		return err
	}
	latestKey := s.key("latest")
	historyKey := s.key("history")
	pipe := s.client.TxPipeline()
	pipe.Set(ctx, latestKey, payload, s.ttl)
	pipe.LPush(ctx, historyKey, payload)
	pipe.LTrim(ctx, historyKey, 0, historyLimit-1)
	pipe.Expire(ctx, historyKey, s.ttl)
	_, err = pipe.Exec(ctx)
	s.metrics.CacheOperation("set_latest", err)
	return err
}

func (s *Store) GetLatest(ctx context.Context) (analytics.Snapshot, bool, error) {
	payload, err := s.client.Get(ctx, s.key("latest")).Bytes()
	if errors.Is(err, redis.Nil) {
		s.metrics.CacheOperation("get_latest", nil)
		return analytics.Snapshot{}, false, nil
	}
	if err != nil {
		s.metrics.CacheOperation("get_latest", err)
		return analytics.Snapshot{}, false, err
	}
	var snapshot analytics.Snapshot
	if err := json.Unmarshal(payload, &snapshot); err != nil {
		s.metrics.CacheOperation("get_latest", err)
		return analytics.Snapshot{}, false, err
	}
	s.metrics.CacheOperation("get_latest", nil)
	return snapshot, true, nil
}

func (s *Store) GetHistory(ctx context.Context, limit int64) ([]analytics.Snapshot, error) {
	if limit <= 0 || limit > historyLimit {
		limit = historyLimit
	}
	values, err := s.client.LRange(ctx, s.key("history"), 0, limit-1).Result()
	if err != nil {
		s.metrics.CacheOperation("get_history", err)
		return nil, err
	}
	snapshots := make([]analytics.Snapshot, 0, len(values))
	for _, value := range values {
		var snapshot analytics.Snapshot
		if err := json.Unmarshal([]byte(value), &snapshot); err != nil {
			s.metrics.CacheOperation("get_history", err)
			return nil, err
		}
		snapshots = append(snapshots, snapshot)
	}
	s.metrics.CacheOperation("get_history", nil)
	return snapshots, nil
}

func (s *Store) Close() error {
	return s.client.Close()
}

func (s *Store) key(suffix string) string {
	return s.prefix + ":" + suffix
}

type Writer struct {
	store     *Store
	interval  time.Duration
	metrics   *telemetry.Metrics
	logger    *slog.Logger
	input     chan analytics.Snapshot
	startOnce sync.Once
	wg        sync.WaitGroup
}

func NewWriter(store *Store, interval time.Duration, metrics *telemetry.Metrics, logger *slog.Logger) *Writer {
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}
	return &Writer{
		store:    store,
		interval: interval,
		metrics:  metrics,
		logger:   logger,
		input:    make(chan analytics.Snapshot, 1),
	}
}

func (w *Writer) Start(ctx context.Context) {
	w.startOnce.Do(func() {
		w.wg.Add(1)
		go w.run(ctx)
	})
}

func (w *Writer) Wait() {
	w.wg.Wait()
}

func (w *Writer) Publish(snapshot analytics.Snapshot) {
	select {
	case w.input <- snapshot:
	default:
		select {
		case <-w.input:
		default:
		}
		select {
		case w.input <- snapshot:
		default:
		}
	}
}

func (w *Writer) run(ctx context.Context) {
	defer w.wg.Done()
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	var pending *analytics.Snapshot
	for {
		select {
		case <-ctx.Done():
			for {
				select {
				case snapshot := <-w.input:
					pending = &snapshot
				default:
					if pending != nil {
						w.flush(*pending)
					}
					return
				}
			}
		case snapshot := <-w.input:
			pending = &snapshot
		case <-ticker.C:
			if pending != nil {
				w.flush(*pending)
				pending = nil
			}
		}
	}
}

func (w *Writer) flush(snapshot analytics.Snapshot) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := w.store.SetLatest(ctx, snapshot); err != nil {
		w.logger.Warn("redis cache write failed", "error", err)
	}
}
