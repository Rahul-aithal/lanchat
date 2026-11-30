// Package usage reports how much CPU and memory this process is using.
package usage

import (
	"runtime"
	"time"
)

type Snapshot struct {
	CPU        float64       // percent of one core since the previous sample (can exceed 100 on multi-core)
	CPUTime    time.Duration // total CPU time used by the process
	Mem        uint64        // bytes the Go runtime holds from the OS (close to resident memory)
	Goroutines int
	Uptime     time.Duration
}

// Sampler computes CPU percentage from the change between successive samples.
type Sampler struct {
	start, lastWall time.Time
	lastCPU         time.Duration
}

func NewSampler() *Sampler {
	now := time.Now()
	return &Sampler{start: now, lastWall: now, lastCPU: cpuTime()}
}

func (s *Sampler) Sample() Snapshot {
	now, cpu := time.Now(), cpuTime()
	var pct float64
	if wall := now.Sub(s.lastWall); wall > 0 {
		pct = float64(cpu-s.lastCPU) / float64(wall) * 100
	}
	s.lastWall, s.lastCPU = now, cpu
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return Snapshot{CPU: max(pct, 0), CPUTime: cpu, Mem: ms.Sys - ms.HeapReleased, Goroutines: runtime.NumGoroutine(), Uptime: now.Sub(s.start)}
}
