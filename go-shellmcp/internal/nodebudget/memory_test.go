package nodebudget

import (
	"strings"
	"testing"
)

func TestHubMemoryLimits(t *testing.T) {
	for _, tc := range []struct {
		ramMiB         int64
		raw            string
		hard, goTarget int64
		fails          bool
	}{
		{512, "", 128 << 20, 40 << 20, false},
		{1024, "", 256 << 20, 80 << 20, false},
		{2048, "", 512 << 20, 160 << 20, false},
		{8192, "", 1024 << 20, 640 << 20, false},
		{65536, "", 1024 << 20, 640 << 20, false},
		{1024, "512", 512 << 20, 320 << 20, false},
		{1024, "1024", 1024 << 20, 640 << 20, false},
		{1024, "3072", 3072 << 20, 1920 << 20, false},
		{1024, "1048576", 1048576 << 20, 655360 << 20, false},
		{1024, "511", 0, 0, true},
		{1024, "0", 0, 0, true},
		{1024, "-1", 0, 0, true},
		{1024, "3G", 0, 0, true},
		{1024, "512.5", 0, 0, true},
		{1024, " 512", 0, 0, true},
		{1024, "1048577", 0, 0, true},
		{1024, "99999999999", 0, 0, true},
	} {
		got, err := hubMemoryLimits(tc.ramMiB<<20, tc.raw)
		if tc.fails != (err != nil) || got != (hubMemory{tc.hard, tc.goTarget}) {
			t.Errorf("ram=%d MiB %q: %+v %v", tc.ramMiB, tc.raw, got, err)
		}
	}
}

func TestHubMemorySettingErrorNamesTheSetting(t *testing.T) {
	_, err := hubMemoryLimits(1<<30, "3G")
	if err == nil || !strings.Contains(err.Error(), "GPTADMIN_NODE_HUB_MEMORY_MB") {
		t.Fatalf("unclear error: %v", err)
	}
}
