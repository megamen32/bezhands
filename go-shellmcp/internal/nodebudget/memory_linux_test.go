package nodebudget_test

import (
	"testing"

	"github.com/megamen32/gptadmin/go-shellmcp/internal/nodebudget"
)

func TestMachineMemory(t *testing.T) {
	for _, row := range []struct{ ram, soft, hard int64 }{
		{512, 40, 128}, {1024, 80, 256}, {2048, 160, 512},
		{8192, 640, 1024}, {65536, 640, 1024},
	} {
		soft, hard := nodebudget.MemoryBudget(row.ram << 20)
		if soft != row.soft<<20 || hard != row.hard<<20 {
			t.Errorf("%d MiB: Go=%d hub=%d", row.ram, soft, hard)
		}
	}
}
