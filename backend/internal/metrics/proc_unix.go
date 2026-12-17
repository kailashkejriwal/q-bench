//go:build unix

package metrics

import (
	goruntime "runtime"
	"syscall"
	"time"
)

func statfs(path string) (used, free int64, err error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, 0, err
	}
	bsize := uint64(st.Bsize)
	return int64((st.Blocks - st.Bfree) * bsize), int64(st.Bavail * bsize), nil
}

// readRusage returns this process's cumulative CPU time and peak RSS in bytes.
func readRusage() (time.Duration, int64, error) {
	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &ru); err != nil {
		return 0, 0, err
	}
	cpu := time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
	rss := int64(ru.Maxrss)
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "ios" {
		rss *= 1024 // kilobytes everywhere except Apple platforms
	}
	return cpu, rss, nil
}
