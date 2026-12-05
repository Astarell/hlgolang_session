package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	HTTPAddr           string
	PprofAddr          string
	EnablePprof        bool
	ReadHeaderTimeout  time.Duration
	ReadTimeout        time.Duration
	WriteTimeout       time.Duration
	IdleTimeout        time.Duration
	ShutdownTimeout    time.Duration
	MaxBodyBytes       int64
	RedisAddr          string
	RedisPassword      string
	RedisDB            int
	RedisTTL           time.Duration
	RedisPrefix        string
	RedisDialTimeout   time.Duration
	RedisReadTimeout   time.Duration
	RedisWriteTimeout  time.Duration
	WindowSize         int
	ZThreshold         float64
	MinSamples         int
	QueueSize          int
	CacheFlushInterval time.Duration
	LogLevel           slog.Level
}

func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:           envString("HTTP_ADDR", ":8080"),
		PprofAddr:          envString("PPROF_ADDR", ":6060"),
		ReadHeaderTimeout:  5 * time.Second,
		ReadTimeout:        15 * time.Second,
		WriteTimeout:       15 * time.Second,
		IdleTimeout:        60 * time.Second,
		ShutdownTimeout:    10 * time.Second,
		MaxBodyBytes:       64 << 10,
		RedisAddr:          envString("REDIS_ADDR", "localhost:6379"),
		RedisPassword:      os.Getenv("REDIS_PASSWORD"),
		RedisTTL:           5 * time.Minute,
		RedisPrefix:        envString("REDIS_PREFIX", "iot"),
		RedisDialTimeout:   2 * time.Second,
		RedisReadTimeout:   2 * time.Second,
		RedisWriteTimeout:  2 * time.Second,
		WindowSize:         50,
		ZThreshold:         2,
		MinSamples:         10,
		QueueSize:          8192,
		CacheFlushInterval: 100 * time.Millisecond,
		LogLevel:           slog.LevelInfo,
	}

	var err error
	if cfg.EnablePprof, err = envBool("ENABLE_PPROF", false); err != nil {
		return Config{}, err
	}
	if cfg.RedisDB, err = envInt("REDIS_DB", cfg.RedisDB); err != nil {
		return Config{}, err
	}
	if cfg.RedisTTL, err = envDuration("REDIS_TTL", cfg.RedisTTL); err != nil {
		return Config{}, err
	}
	if cfg.RedisDialTimeout, err = envDuration("REDIS_DIAL_TIMEOUT", cfg.RedisDialTimeout); err != nil {
		return Config{}, err
	}
	if cfg.RedisReadTimeout, err = envDuration("REDIS_READ_TIMEOUT", cfg.RedisReadTimeout); err != nil {
		return Config{}, err
	}
	if cfg.RedisWriteTimeout, err = envDuration("REDIS_WRITE_TIMEOUT", cfg.RedisWriteTimeout); err != nil {
		return Config{}, err
	}
	if cfg.WindowSize, err = envInt("WINDOW_SIZE", cfg.WindowSize); err != nil {
		return Config{}, err
	}
	if cfg.ZThreshold, err = envFloat("Z_THRESHOLD", cfg.ZThreshold); err != nil {
		return Config{}, err
	}
	if cfg.MinSamples, err = envInt("MIN_SAMPLES", cfg.MinSamples); err != nil {
		return Config{}, err
	}
	if cfg.QueueSize, err = envInt("QUEUE_SIZE", cfg.QueueSize); err != nil {
		return Config{}, err
	}
	if cfg.CacheFlushInterval, err = envDuration("CACHE_FLUSH_INTERVAL", cfg.CacheFlushInterval); err != nil {
		return Config{}, err
	}
	if cfg.MaxBodyBytes, err = envInt64("MAX_BODY_BYTES", cfg.MaxBodyBytes); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = envDuration("SHUTDOWN_TIMEOUT", cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.LogLevel, err = envLogLevel("LOG_LEVEL", cfg.LogLevel); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if strings.TrimSpace(c.HTTPAddr) == "" {
		return errors.New("HTTP_ADDR is required")
	}
	if c.WindowSize < 2 || c.WindowSize > 10000 {
		return fmt.Errorf("WINDOW_SIZE must be between 2 and 10000, got %d", c.WindowSize)
	}
	if c.ZThreshold <= 0 || c.ZThreshold > 20 {
		return fmt.Errorf("Z_THRESHOLD must be between 0 and 20, got %g", c.ZThreshold)
	}
	if c.MinSamples < 2 || c.MinSamples > c.WindowSize {
		return fmt.Errorf("MIN_SAMPLES must be between 2 and WINDOW_SIZE, got %d", c.MinSamples)
	}
	if c.QueueSize < 1 || c.QueueSize > 1_000_000 {
		return fmt.Errorf("QUEUE_SIZE must be between 1 and 1000000, got %d", c.QueueSize)
	}
	if c.RedisDB < 0 {
		return fmt.Errorf("REDIS_DB must be non-negative, got %d", c.RedisDB)
	}
	if c.RedisTTL <= 0 {
		return errors.New("REDIS_TTL must be positive")
	}
	if c.CacheFlushInterval <= 0 {
		return errors.New("CACHE_FLUSH_INTERVAL must be positive")
	}
	if c.MaxBodyBytes <= 0 {
		return errors.New("MAX_BODY_BYTES must be positive")
	}
	if c.ShutdownTimeout <= 0 {
		return errors.New("SHUTDOWN_TIMEOUT must be positive")
	}
	if c.EnablePprof && strings.TrimSpace(c.PprofAddr) == "" {
		return errors.New("PPROF_ADDR is required when ENABLE_PPROF is true")
	}
	return nil
}

func envString(key, fallback string) string {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	return strings.TrimSpace(value)
}

func envBool(key string, fallback bool) (bool, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(value))
	if err != nil {
		return false, fmt.Errorf("parsing %s: %w", key, err)
	}
	return parsed, nil
}

func envInt(key string, fallback int) (int, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("parsing %s: %w", key, err)
	}
	return parsed, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parsing %s: %w", key, err)
	}
	return parsed, nil
}

func envFloat(key string, fallback float64) (float64, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0, fmt.Errorf("parsing %s: %w", key, err)
	}
	return parsed, nil
}

func envDuration(key string, fallback time.Duration) (time.Duration, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("parsing %s: %w", key, err)
	}
	return parsed, nil
}

func envLogLevel(key string, fallback slog.Level) (slog.Level, error) {
	value, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("invalid %s %q", key, value)
	}
}
