//go:build !windows

package vm

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestOrphanTerminationRechecksOwnerAfterQMP(t *testing.T) {
	inst := &limatype.Instance{Name: "fixture", Dir: t.TempDir(), Status: limatype.StatusBroken, VMType: limatype.QEMU, DriverPID: os.Getpid()}
	signal := func(os.Signal) error {
		t.Fatal("issued a stop to an unverified PID")
		return nil
	}
	if err := terminateOrphanedQEMU(context.Background(), inst, signal); err == nil {
		t.Fatal("accepted a PID owned by the test runner")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := terminateOrphanedQEMU(ctx, inst, signal); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation: %v", err)
	}
}
