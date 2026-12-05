package config

import (
	"log/slog"
	"testing"
	"time"
)

func TestConfigValidate(t *testing.T) {
	t.Parallel()
	valid := Config{
		HTTPAddr:           ":8080",
		PprofAddr:          ":6060",
		WindowSize:         50,
		ZThreshold:         2,
		MinSamples:         10,
		QueueSize:          8192,
		RedisDB:            0,
		RedisTTL:           time.Minute,
		CacheFlushInterval: 100 * time.Millisecond,
		MaxBodyBytes:       1024,
		ShutdownTimeout:    time.Second,
	}
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{name: "valid", mutate: func(*Config) {}},
		{name: "empty http addr", mutate: func(c *Config) { c.HTTPAddr = "" }, wantErr: true},
		{name: "small window", mutate: func(c *Config) { c.WindowSize = 1 }, wantErr: true},
		{name: "bad threshold", mutate: func(c *Config) { c.ZThreshold = 0 }, wantErr: true},
		{name: "bad min samples", mutate: func(c *Config) { c.MinSamples = 51 }, wantErr: true},
		{name: "bad queue", mutate: func(c *Config) { c.QueueSize = 0 }, wantErr: true},
		{name: "negative redis db", mutate: func(c *Config) { c.RedisDB = -1 }, wantErr: true},
		{name: "bad ttl", mutate: func(c *Config) { c.RedisTTL = 0 }, wantErr: true},
		{name: "bad flush", mutate: func(c *Config) { c.CacheFlushInterval = 0 }, wantErr: true},
		{name: "bad body limit", mutate: func(c *Config) { c.MaxBodyBytes = 0 }, wantErr: true},
		{name: "pprof without address", mutate: func(c *Config) { c.EnablePprof = true; c.PprofAddr = "" }, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			cfg := valid
			test.mutate(&cfg)
			err := cfg.Validate()
			if test.wantErr && err == nil {
				t.Fatal("expected an error")
			}
			if !test.wantErr && err != nil {
				t.Fatalf("validate: %v", err)
			}
		})
	}
}

func TestEnvironmentParsers(t *testing.T) {
	t.Setenv("TEST_INT", "42")
	t.Setenv("TEST_FLOAT", "2.5")
	t.Setenv("TEST_DURATION", "150ms")
	t.Setenv("TEST_LEVEL", "debug")
	if got, err := envInt("TEST_INT", 0); err != nil || got != 42 {
		t.Fatalf("envInt = %d, %v", got, err)
	}
	if got, err := envFloat("TEST_FLOAT", 0); err != nil || got != 2.5 {
		t.Fatalf("envFloat = %v, %v", got, err)
	}
	if got, err := envDuration("TEST_DURATION", 0); err != nil || got != 150*time.Millisecond {
		t.Fatalf("envDuration = %v, %v", got, err)
	}
	if got, err := envLogLevel("TEST_LEVEL", slog.LevelInfo); err != nil || got != slog.LevelDebug {
		t.Fatalf("envLogLevel = %v, %v", got, err)
	}
}

func TestInvalidEnvironmentValue(t *testing.T) {
	t.Setenv("TEST_BAD_INT", "not-an-int")
	if _, err := envInt("TEST_BAD_INT", 0); err == nil {
		t.Fatal("expected an error")
	}
	t.Setenv("TEST_BAD_DURATION", "tomorrow")
	if _, err := envDuration("TEST_BAD_DURATION", 0); err == nil {
		t.Fatal("expected an error")
	}
}
