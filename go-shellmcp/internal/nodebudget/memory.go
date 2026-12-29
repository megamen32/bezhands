package nodebudget

import (
	"fmt"
	"strconv"
)

const (
	minHubMemoryMB = 512
	maxHubMemoryMB = 1 << 20
)

type hubMemory struct{ hard, goTarget int64 }

// MemoryBudget returns Go's target and the hub leaf ceiling in bytes.
func MemoryBudget(ram int64) (int64, int64) {
	return min(ram/64*5, 640<<20), min(ram/4, 1024<<20)
}

// hubMemoryLimits sizes the Hub leaf from RAM or an explicit limit in MiB.
// The Go target stays at 5/8 of the hard limit: a Hub whose live data reaches
// the target collects garbage without pause, and one burst above the hard
// limit gets it killed by the kernel.
func hubMemoryLimits(ram int64, raw string) (hubMemory, error) {
	goTarget, hard := MemoryBudget(ram)
	if raw != "" {
		mb, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || mb < minHubMemoryMB || mb > maxHubMemoryMB {
			return hubMemory{}, fmt.Errorf("GPTADMIN_NODE_HUB_MEMORY_MB must be a whole number of MiB from %d to %d", minHubMemoryMB, maxHubMemoryMB)
		}
		hard = mb << 20
		goTarget = hard / 8 * 5
	}
	return hubMemory{hard: hard, goTarget: goTarget}, nil
}
