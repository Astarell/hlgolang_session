package analytics

import (
	"testing"
	"time"

	"github.com/artem/iot-analytics-service/internal/model"
)

func BenchmarkSnapshotRead(b *testing.B) {
	engine := New(Config{
		WindowSize: 50,
		ZThreshold: 2,
		MinSamples: 10,
		QueueSize:  1,
	}, nil)
	now := time.Now().UTC()
	for i := 0; i < 50; i++ {
		snapshot := engine.process(model.Metric{
			Timestamp: now.Add(time.Duration(i) * time.Second),
			CPU:       50 + float64(i%5),
			RPS:       500 + float64(i%10),
		})
		engine.snapshot.Store(&snapshot)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = engine.Snapshot()
	}
}
