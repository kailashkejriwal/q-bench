// Package metrics samples resource usage from separate sources: the Qdrant container, the host,
// the data-dir filesystem, and the load-generator process (this backend). A nil field means the
// source is unavailable on this platform; values are never substituted.
package metrics

import (
	"context"
	"errors"
	"time"

	"qbench/internal/contract"
	"qbench/internal/runtime"
)

var errUnsupported = errors.New("not supported on this platform")

type Sampler struct {
	Runtime     runtime.Runtime
	ContainerID string
	DataDir     string
	// StoragePath is Qdrant's storage path inside the container.
	StoragePath string
	Interval    time.Duration

	prevHost    hostCPU
	prevHostOK  bool
	prevProc    time.Duration
	prevAt      time.Time
	diskBase    [2]int64
	diskBaseOK  bool
	storageSize int64
	n           int
}

// Run samples until ctx is done, calling emit for each sample, and returns all samples.
func (s *Sampler) Run(ctx context.Context, emit func(contract.Sample)) []contract.Sample {
	var out []contract.Sample
	t := time.NewTicker(s.Interval)
	defer t.Stop()
	for {
		smp := s.Sample(ctx)
		out = append(out, smp)
		emit(smp)
		select {
		case <-ctx.Done():
			return out
		case <-t.C:
		}
	}
}

func (s *Sampler) Sample(ctx context.Context) contract.Sample {
	now := time.Now()
	smp := contract.Sample{Time: now.UTC()}

	if s.Runtime != nil && s.ContainerID != "" {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		if c, err := s.Runtime.Stats(sctx, s.ContainerID); err == nil {
			smp.Qdrant = c
		}
		cancel()
	}

	if cpu, err := readHostCPU(); err == nil {
		if s.prevHostOK && cpu.total > s.prevHost.total {
			busy := float64((cpu.total - s.prevHost.total) - (cpu.idle - s.prevHost.idle))
			h := &contract.HostSample{CPUPercent: 100 * busy / float64(cpu.total-s.prevHost.total)}
			if used, total, err := readHostMem(); err == nil {
				h.MemoryUsedBytes, h.MemoryTotalBytes = used, total
			}
			smp.Host = h
		}
		s.prevHost, s.prevHostOK = cpu, true
	}

	if used, free, err := statfs(s.DataDir); err == nil {
		d := &contract.DiskSample{DataDirUsedBytes: used, DataDirFreeBytes: free}
		if s.n%5 == 0 {
			s.storageSize = s.FinalStorageSize(ctx)
		}
		d.QdrantStorageSize = s.storageSize
		if r, w, err := readDiskIO(); err == nil {
			if !s.diskBaseOK {
				s.diskBase, s.diskBaseOK = [2]int64{r, w}, true
			}
			dr, dw := r-s.diskBase[0], w-s.diskBase[1]
			d.ReadBytes, d.WriteBytes = &dr, &dw
		}
		smp.Disk = d
	}

	if cpu, rss, err := readRusage(); err == nil {
		p := &contract.ProcessSample{MaxRSSBytes: rss}
		if !s.prevAt.IsZero() {
			if wall := now.Sub(s.prevAt); wall > 0 {
				p.CPUPercent = 100 * float64(cpu-s.prevProc) / float64(wall)
			}
		}
		s.prevProc = cpu
		smp.LoadGen = p
	}
	s.prevAt = now
	s.n++
	return smp
}

// FinalStorageSize measures Qdrant's storage inside the container; 0 means unavailable.
func (s *Sampler) FinalStorageSize(ctx context.Context) int64 {
	if s.Runtime == nil || s.ContainerID == "" || s.StoragePath == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	n, err := s.Runtime.PathSize(ctx, s.ContainerID, s.StoragePath)
	if err != nil {
		return 0
	}
	return n
}

// Summarize reduces samples to peaks, listing sources that produced no data.
func Summarize(samples []contract.Sample) contract.ResourceSummary {
	var r contract.ResourceSummary
	maxF := func(dst **float64, v float64) {
		if *dst == nil || v > **dst {
			*dst = &v
		}
	}
	maxI := func(dst **int64, v int64) {
		if *dst == nil || v > **dst {
			*dst = &v
		}
	}
	for _, s := range samples {
		if s.Qdrant != nil {
			maxF(&r.QdrantPeakCPUPercent, s.Qdrant.CPUPercent)
			maxI(&r.QdrantPeakMemoryBytes, s.Qdrant.MemoryBytes)
		}
		if s.Host != nil {
			maxF(&r.HostPeakCPUPercent, s.Host.CPUPercent)
			if s.Host.MemoryTotalBytes > 0 {
				maxI(&r.HostPeakMemoryBytes, s.Host.MemoryUsedBytes)
			}
		}
		if s.Disk != nil && s.Disk.QdrantStorageSize > 0 {
			maxI(&r.QdrantStorageBytes, s.Disk.QdrantStorageSize)
		}
		if s.LoadGen != nil {
			maxF(&r.LoadGenPeakCPUPercent, s.LoadGen.CPUPercent)
			maxI(&r.LoadGenMaxRSSBytes, s.LoadGen.MaxRSSBytes)
		}
	}
	if r.QdrantPeakCPUPercent == nil {
		r.Unavailable = append(r.Unavailable, "qdrant_container: docker stats returned no samples")
	}
	if r.HostPeakCPUPercent == nil {
		r.Unavailable = append(r.Unavailable, "host_cpu_ram: requires Linux /proc")
	}
	if r.LoadGenPeakCPUPercent == nil {
		r.Unavailable = append(r.Unavailable, "load_generator: process usage unavailable")
	}
	return r
}
