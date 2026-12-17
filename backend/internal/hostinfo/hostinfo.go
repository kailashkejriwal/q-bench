package hostinfo

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"qbench/internal/contract"
)

// Provider collects host info; DataDir is used for disk stats.
type Provider struct {
	DataDir string
	// Optional container limits to expose alongside host specs
	QdrantCPUs   string
	QdrantMemory string
}

func (p Provider) Get() contract.HostInfo {
	info := contract.HostInfo{
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
		CPUCores: runtime.NumCPU(),
		GoVersion: runtime.Version(),
	}
	if h, err := os.Hostname(); err == nil {
		info.Hostname = h
	}
	if model, err := cpuModel(); err == nil {
		info.CPUModel = model
	}
	if total, avail, err := memInfo(); err == nil {
		info.MemoryTotalBytes = total
		info.MemoryAvailableBytes = avail
	}
	if total, free, used, err := diskInfo(p.DataDir); err == nil {
		info.DiskTotalBytes = total
		info.DiskFreeBytes = free
		info.DiskUsedBytes = used
	}
	if p.QdrantCPUs != "" {
		info.QdrantCPUs = p.QdrantCPUs
	}
	if p.QdrantMemory != "" {
		info.QdrantMemory = p.QdrantMemory
	}
	return info
}

func cpuModel() (string, error) {
	// Linux: /proc/cpuinfo
	if runtime.GOOS == "linux" {
		f, err := os.Open("/proc/cpuinfo")
		if err != nil {
			return "", err
		}
		defer f.Close()
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "model name") {
				_, v, ok := strings.Cut(line, ":")
				if ok {
					return strings.TrimSpace(v), nil
				}
			}
		}
		if err := sc.Err(); err != nil {
			return "", err
		}
		return "", fmt.Errorf("model name not found")
	}
	// Darwin: sysctl
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output()
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(string(out)), nil
	}
	return "", fmt.Errorf("unsupported OS")
}

func memInfo() (total, available int64, err error) {
	if runtime.GOOS == "linux" {
		raw, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, 0, err
		}
		vals := map[string]int64{}
		for _, line := range strings.Split(string(raw), "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			f := strings.Fields(v)
			if len(f) > 0 {
				n, _ := strconv.ParseInt(f[0], 10, 64)
				vals[k] = n * 1024
			}
		}
		total = vals["MemTotal"]
		avail := vals["MemAvailable"]
		if total == 0 {
			return 0, 0, fmt.Errorf("MemTotal missing")
		}
		return total, avail, nil
	}
	if runtime.GOOS == "darwin" {
		out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
		if err != nil {
			return 0, 0, err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if err != nil {
			return 0, 0, err
		}
		return n, 0, nil
	}
	return 0, 0, fmt.Errorf("unsupported OS")
}

func diskInfo(path string) (total, free, used int64, err error) {
	if path == "" {
		path = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, 0, err
	}
	bsize := int64(st.Bsize)
	total = int64(st.Blocks) * bsize
	free = int64(st.Bavail) * bsize
	used = int64(st.Blocks-st.Bfree) * bsize
	return total, free, used, nil
}
