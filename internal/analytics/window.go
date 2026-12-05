package analytics

import (
	"math"

	"github.com/artem/iot-analytics-service/internal/model"
)

type window struct {
	size       int
	cpu        []float64
	rps        []float64
	next       int
	count      int
	deltaCPU   []float64
	deltaRPS   []float64
	deltaNext  int
	deltaCount int
}

type windowStats struct {
	count   int
	cpuMean float64
	cpuStd  float64
	rpsMean float64
	rpsStd  float64
}

func newWindow(size int) *window {
	return &window{
		size:     size,
		cpu:      make([]float64, size),
		rps:      make([]float64, size),
		deltaCPU: make([]float64, size),
		deltaRPS: make([]float64, size),
	}
}

func (w *window) add(metric model.Metric) {
	w.cpu[w.next] = metric.CPU
	w.rps[w.next] = metric.RPS
	w.next = (w.next + 1) % w.size
	if w.count < w.size {
		w.count++
	}
}

func (w *window) addDelta(cpu, rps float64) {
	w.deltaCPU[w.deltaNext] = cpu
	w.deltaRPS[w.deltaNext] = rps
	w.deltaNext = (w.deltaNext + 1) % w.size
	if w.deltaCount < w.size {
		w.deltaCount++
	}
}

func (w *window) stats() windowStats {
	return calculateStats(w.cpu, w.rps, w.count)
}

func (w *window) deltaStats() windowStats {
	return calculateStats(w.deltaCPU, w.deltaRPS, w.deltaCount)
}

func calculateStats(cpuValues, rpsValues []float64, count int) windowStats {
	if count == 0 {
		return windowStats{}
	}
	var cpuSum, cpuSquares, rpsSum, rpsSquares float64
	for i := 0; i < count; i++ {
		cpu := cpuValues[i]
		rps := rpsValues[i]
		cpuSum += cpu
		cpuSquares += cpu * cpu
		rpsSum += rps
		rpsSquares += rps * rps
	}
	cpuMean := cpuSum / float64(count)
	rpsMean := rpsSum / float64(count)
	return windowStats{
		count:   count,
		cpuMean: cpuMean,
		cpuStd:  math.Sqrt(variance(cpuSum, cpuSquares, count)),
		rpsMean: rpsMean,
		rpsStd:  math.Sqrt(variance(rpsSum, rpsSquares, count)),
	}
}

func variance(sum, squares float64, count int) float64 {
	if count < 2 {
		return 0
	}
	value := (squares - sum*sum/float64(count)) / float64(count-1)
	if value < 0 {
		return 0
	}
	return value
}
