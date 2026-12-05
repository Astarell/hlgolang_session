package synth

import (
	"math"
	"math/rand/v2"
	"time"

	"github.com/artem/iot-analytics-service/internal/analytics"
	"github.com/artem/iot-analytics-service/internal/model"
)

type Options struct {
	Points      int
	Seed        uint64
	Noise       float64
	AnomalyRate float64
	Interval    time.Duration
	BaseRPS     float64
	BaseCPU     float64
}

type Sample struct {
	Metric  model.Metric
	Anomaly bool
}

type Report struct {
	Points            int     `json:"points"`
	Warmup            int     `json:"warmup"`
	WindowSize        int     `json:"window_size"`
	Threshold         float64 `json:"threshold"`
	AccuracyRPS       float64 `json:"accuracy_rps"`
	AccuracyCPU       float64 `json:"accuracy_cpu"`
	AccuracyCombined  float64 `json:"accuracy_combined"`
	FalsePositiveRate float64 `json:"false_positive_rate"`
	Precision         float64 `json:"precision"`
	Recall            float64 `json:"recall"`
	TruePositive      int     `json:"true_positive"`
	FalsePositive     int     `json:"false_positive"`
	TrueNegative      int     `json:"true_negative"`
	FalseNegative     int     `json:"false_negative"`
	AnomaliesInjected int     `json:"anomalies_injected"`
	FalsePositiveRPS  int     `json:"false_positive_rps"`
	FalsePositiveCPU  int     `json:"false_positive_cpu"`
	DetectedRPS       int     `json:"detected_rps"`
	DetectedCPU       int     `json:"detected_cpu"`
}

func Generate(options Options) []Sample {
	if options.Points <= 0 {
		options.Points = 10_000
	}
	if options.Noise <= 0 {
		options.Noise = 4
	}
	if options.AnomalyRate < 0 {
		options.AnomalyRate = 0
	}
	if options.Interval <= 0 {
		options.Interval = time.Second
	}
	if options.BaseRPS <= 0 {
		options.BaseRPS = 500
	}
	if options.BaseCPU <= 0 {
		options.BaseCPU = 45
	}
	rng := rand.New(rand.NewPCG(options.Seed, options.Seed^0x9e3779b97f4a7c15))
	start := time.Now().UTC().Add(-time.Duration(options.Points) * options.Interval)
	samples := make([]Sample, 0, options.Points)
	cooldown := 0
	for i := 0; i < options.Points; i++ {
		timestamp := start.Add(time.Duration(i) * options.Interval)
		rps := options.BaseRPS + 35*math.Sin(float64(i)/25) + 15*math.Sin(float64(i)/7) + rng.NormFloat64()*options.Noise
		cpu := options.BaseCPU + rps*0.04 + rng.NormFloat64()*options.Noise*0.2
		anomaly := false
		if cooldown > 0 {
			cooldown--
		} else if rng.Float64() < options.AnomalyRate {
			anomaly = true
			rps += 180 + rng.Float64()*120
			cpu += 20 + rng.Float64()*10
			cooldown = 10
		}
		rps = math.Max(0, rps)
		cpu = math.Min(100, math.Max(0, cpu))
		samples = append(samples, Sample{
			Metric: model.Metric{
				Timestamp: timestamp,
				CPU:       cpu,
				RPS:       rps,
				DeviceID:  "synthetic",
			},
			Anomaly: anomaly,
		})
	}
	return samples
}

func Evaluate(samples []Sample, cfg analytics.Config) Report {
	metrics := make([]model.Metric, len(samples))
	for i, sample := range samples {
		metrics[i] = sample.Metric
	}
	snapshots := analytics.Evaluate(metrics, cfg)
	warmup := cfg.MinSamples
	if warmup <= 0 {
		warmup = 10
	}
	if warmup >= len(snapshots) {
		return Report{Points: len(samples), Warmup: warmup, WindowSize: cfg.WindowSize, Threshold: cfg.ZThreshold}
	}
	correctRPS := 0
	correctCPU := 0
	accuracyTotal := 0
	for i := warmup; i < len(snapshots)-1; i++ {
		prediction := snapshots[i].Prediction
		actual := samples[i+1].Metric
		if relativeError(prediction.RPS, actual.RPS) <= 0.10 {
			correctRPS++
		}
		if relativeError(prediction.CPU, actual.CPU) <= 0.10 {
			correctCPU++
		}
		accuracyTotal++
	}
	var truePositive, falsePositive, trueNegative, falseNegative int
	var falsePositiveRPS, falsePositiveCPU, detectedRPS, detectedCPU int
	anomaliesInjected := 0
	for i := warmup; i < len(snapshots); i++ {
		if samples[i].Anomaly {
			anomaliesInjected++
		}
		rpsDetected := math.Abs(snapshots[i].ZScore.RPS) > cfg.ZThreshold
		cpuDetected := math.Abs(snapshots[i].ZScore.CPU) > cfg.ZThreshold
		if samples[i].Anomaly {
			if rpsDetected {
				detectedRPS++
			}
			if cpuDetected {
				detectedCPU++
			}
		} else {
			if rpsDetected {
				falsePositiveRPS++
			}
			if cpuDetected {
				falsePositiveCPU++
			}
		}
		switch {
		case samples[i].Anomaly && snapshots[i].Anomaly:
			truePositive++
		case samples[i].Anomaly && !snapshots[i].Anomaly:
			falseNegative++
		case !samples[i].Anomaly && snapshots[i].Anomaly:
			falsePositive++
		default:
			trueNegative++
		}
	}
	report := Report{
		Points:            len(samples),
		Warmup:            warmup,
		WindowSize:        cfg.WindowSize,
		Threshold:         cfg.ZThreshold,
		TruePositive:      truePositive,
		FalsePositive:     falsePositive,
		TrueNegative:      trueNegative,
		FalseNegative:     falseNegative,
		AnomaliesInjected: anomaliesInjected,
		FalsePositiveRPS:  falsePositiveRPS,
		FalsePositiveCPU:  falsePositiveCPU,
		DetectedRPS:       detectedRPS,
		DetectedCPU:       detectedCPU,
	}
	if accuracyTotal > 0 {
		report.AccuracyRPS = float64(correctRPS) / float64(accuracyTotal)
		report.AccuracyCPU = float64(correctCPU) / float64(accuracyTotal)
		report.AccuracyCombined = (report.AccuracyRPS + report.AccuracyCPU) / 2
	}
	if trueNegative+falsePositive > 0 {
		report.FalsePositiveRate = float64(falsePositive) / float64(trueNegative+falsePositive)
	}
	if truePositive+falsePositive > 0 {
		report.Precision = float64(truePositive) / float64(truePositive+falsePositive)
	}
	if truePositive+falseNegative > 0 {
		report.Recall = float64(truePositive) / float64(truePositive+falseNegative)
	}
	return report
}

func relativeError(prediction, actual float64) float64 {
	scale := math.Max(math.Abs(actual), 1)
	return math.Abs(prediction-actual) / scale
}
