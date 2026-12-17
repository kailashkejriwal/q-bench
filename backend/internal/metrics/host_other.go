//go:build !linux

package metrics

type hostCPU struct{ idle, total uint64 }

func readHostCPU() (hostCPU, error)               { return hostCPU{}, errUnsupported }
func readHostMem() (used, total int64, err error) { return 0, 0, errUnsupported }
func readDiskIO() (read, write int64, err error)  { return 0, 0, errUnsupported }
