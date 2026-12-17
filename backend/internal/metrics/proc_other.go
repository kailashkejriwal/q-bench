//go:build !unix

package metrics

import "time"

func statfs(string) (int64, int64, error)       { return 0, 0, errUnsupported }
func readRusage() (time.Duration, int64, error) { return 0, 0, errUnsupported }
