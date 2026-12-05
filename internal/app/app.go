package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/cache"
	"github.com/artem/iot-analytics-service/internal/config"
	"github.com/artem/iot-analytics-service/internal/httpapi"
	"github.com/artem/iot-analytics-service/internal/telemetry"
)

type App struct {
	cfg     config.Config
	logger  *slog.Logger
	metrics *telemetry.Metrics
	store   *cache.Store
	writer  *cache.Writer
	engine  *analytics.Engine
	server  *httpapi.Server
}

func New(cfg config.Config, logger *slog.Logger, version, commit string) *App {
	metrics := telemetry.New(version, commit)

	var store *cache.Store
	var writer *cache.Writer
	if cfg.RedisAddr != "" {
		store = cache.NewStore(cache.Config{
			Addr:         cfg.RedisAddr,
			Password:     cfg.RedisPassword,
			DB:           cfg.RedisDB,
			TTL:          cfg.RedisTTL,
			Prefix:       cfg.RedisPrefix,
			DialTimeout:  cfg.RedisDialTimeout,
			ReadTimeout:  cfg.RedisReadTimeout,
			WriteTimeout: cfg.RedisWriteTimeout,
		}, metrics)
		writer = cache.NewWriter(store, cfg.CacheFlushInterval, metrics, logger)
	}

	engine := analytics.New(analytics.Config{
		WindowSize: cfg.WindowSize,
		ZThreshold: cfg.ZThreshold,
		MinSamples: cfg.MinSamples,
		QueueSize:  cfg.QueueSize,
	}, func(snapshot analytics.Snapshot, duration time.Duration) {
		metrics.ObserveAnalysis(snapshot, duration)
		if writer != nil {
			writer.Publish(snapshot)
		}
	})

	var cacheClient httpapi.Cache
	if store != nil {
		cacheClient = store
	}
	server := httpapi.New(httpapi.Config{
		Addr:              cfg.HTTPAddr,
		PprofAddr:         cfg.PprofAddr,
		EnablePprof:       cfg.EnablePprof,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout,
		IdleTimeout:       cfg.IdleTimeout,
		ShutdownTimeout:   cfg.ShutdownTimeout,
		MaxBodyBytes:      cfg.MaxBodyBytes,
	}, engine, cacheClient, metrics, logger)

	return &App{
		cfg:     cfg,
		logger:  logger,
		metrics: metrics,
		store:   store,
		writer:  writer,
		engine:  engine,
		server:  server,
	}
}

func (a *App) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if a.store != nil {
		pingCtx, pingCancel := context.WithTimeout(runCtx, 3*time.Second)
		err := a.store.Ping(pingCtx)
		pingCancel()
		if err != nil {
			a.logger.Warn("redis is unavailable, starting in degraded mode", "error", err)
		} else {
			a.logger.Info("redis connection established")
		}
	}

	a.engine.Start(runCtx)
	if a.writer != nil {
		a.writer.Start(runCtx)
	}
	a.logger.Info(
		"service started",
		"http_addr",
		a.cfg.HTTPAddr,
		"redis_addr",
		a.cfg.RedisAddr,
		"window_size",
		a.cfg.WindowSize,
		"z_threshold",
		a.cfg.ZThreshold,
		"queue_size",
		a.cfg.QueueSize,
	)

	err := a.server.Run(runCtx)
	cancel()
	a.engine.Wait()
	if a.writer != nil {
		a.writer.Wait()
	}
	if a.store != nil {
		if closeErr := a.store.Close(); closeErr != nil {
			a.logger.Warn("redis close failed", "error", closeErr)
		}
	}
	return err
}
