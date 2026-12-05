package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxFutureSkew = 5 * time.Minute
	maxMetricAge  = 24 * time.Hour
	maxRPS        = 1_000_000_000
	maxDeviceID   = 128
)

var (
	ErrCPU             = errors.New("cpu must be a finite number between 0 and 100")
	ErrRPS             = errors.New("rps must be a finite number between 0 and 1000000000")
	ErrTimestampFuture = errors.New("timestamp is too far in the future")
	ErrTimestampStale  = errors.New("timestamp is older than 24h")
	ErrDeviceID        = errors.New("device_id is too long")
	ErrTimestamp       = errors.New("timestamp must be RFC3339 or unix seconds, milliseconds, microseconds, or nanoseconds")
)

type Metric struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu"`
	RPS       float64   `json:"rps"`
	DeviceID  string    `json:"device_id,omitempty"`
}

type metricJSON struct {
	Timestamp json.RawMessage `json:"timestamp"`
	CPU       *float64        `json:"cpu"`
	RPS       *float64        `json:"rps"`
	DeviceID  string          `json:"device_id"`
}

func (m *Metric) UnmarshalJSON(data []byte) error {
	var raw metricJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("decode metric: %w", err)
	}
	if raw.CPU == nil {
		return errors.New("cpu is required")
	}
	if raw.RPS == nil {
		return errors.New("rps is required")
	}
	timestamp, err := parseTimestamp(raw.Timestamp)
	if err != nil {
		return err
	}
	m.Timestamp = timestamp
	m.CPU = *raw.CPU
	m.RPS = *raw.RPS
	m.DeviceID = strings.TrimSpace(raw.DeviceID)
	return nil
}

func (m Metric) Normalize(now time.Time) Metric {
	if m.Timestamp.IsZero() {
		m.Timestamp = now.UTC()
	} else {
		m.Timestamp = m.Timestamp.UTC()
	}
	return m
}

func (m Metric) Validate(now time.Time) error {
	if math.IsNaN(m.CPU) || math.IsInf(m.CPU, 0) || m.CPU < 0 || m.CPU > 100 {
		return ErrCPU
	}
	if math.IsNaN(m.RPS) || math.IsInf(m.RPS, 0) || m.RPS < 0 || m.RPS > maxRPS {
		return ErrRPS
	}
	if m.Timestamp.IsZero() {
		return errors.New("timestamp is required")
	}
	if m.Timestamp.After(now.Add(maxFutureSkew)) {
		return ErrTimestampFuture
	}
	if m.Timestamp.Before(now.Add(-maxMetricAge)) {
		return ErrTimestampStale
	}
	if utf8.RuneCountInString(m.DeviceID) > maxDeviceID {
		return ErrDeviceID
	}
	return nil
}

func parseTimestamp(raw json.RawMessage) (time.Time, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return time.Time{}, nil
	}
	if raw[0] == '"' {
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return time.Time{}, fmt.Errorf("decode timestamp: %w", err)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return time.Time{}, nil
		}
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed.UTC(), nil
		}
		number, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return time.Time{}, ErrTimestamp
		}
		return unixTimestamp(number)
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return time.Time{}, ErrTimestamp
	}
	value, err := number.Float64()
	if err != nil {
		return time.Time{}, ErrTimestamp
	}
	return unixTimestamp(value)
}

func unixTimestamp(value float64) (time.Time, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value <= 0 {
		return time.Time{}, ErrTimestamp
	}
	switch {
	case value >= 1e17:
		return time.Unix(0, int64(value)).UTC(), nil
	case value >= 1e14:
		return time.UnixMicro(int64(value)).UTC(), nil
	case value >= 1e11:
		return time.UnixMilli(int64(value)).UTC(), nil
	default:
		seconds := int64(value)
		nanos := int64((value - float64(seconds)) * 1e9)
		return time.Unix(seconds, nanos).UTC(), nil
	}
}
