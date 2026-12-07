//go:build !windows

package daemon

import (
	"os"
	"strconv"
	"strings"
)

func readOSProcessMem() (rssBytes, peakRSSBytes uint64) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, 0
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if val, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			rssBytes = parseProcKB(val)
		} else if val, ok := strings.CutPrefix(line, "VmHWM:"); ok {
			peakRSSBytes = parseProcKB(val)
		}
	}
	return rssBytes, peakRSSBytes
}

func parseProcKB(raw string) uint64 {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return 0
	}
	n, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil {
		return 0
	}
	return n * 1024
}
