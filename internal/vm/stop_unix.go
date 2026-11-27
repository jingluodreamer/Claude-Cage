//go:build !windows

package vm

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lima-vm/lima/v2/pkg/instance"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

func stopInstance(ctx context.Context, inst *limatype.Instance) error {
	return instance.StopGracefully(ctx, inst, false)
}

func stopOrphanedInstance(ctx context.Context, inst *limatype.Instance) error {
	if inst.VMType != limatype.QEMU || inst.HostAgentPID != 0 || inst.DriverPID <= 0 {
		return unconfirmedStop(inst)
	}
	if err := checkExternalDriverPIDs(inst.Dir); err != nil {
		return err
	}
	waitExit := func(d time.Duration) (bool, error) {
		exited := func() bool {
			err := syscall.Kill(inst.DriverPID, 0)
			return errors.Is(err, syscall.ESRCH)
		}
		if exited() {
			return true, nil
		}
		if d <= 0 {
			return false, nil
		}
		deadline := time.Now().Add(d)
		for time.Now().Before(deadline) {
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(25 * time.Millisecond):
			}
			if exited() {
				return true, nil
			}
		}
		return exited(), nil
	}
	return stopOrphanedWithHooks(
		ctx,
		inst.Dir,
		[]string{filepath.Join(inst.Dir, filenames.QMPSock)},
		waitExit,
		func() error {
			proc, err := os.FindProcess(inst.DriverPID)
			if err != nil {
				return err
			}
			defer proc.Release()
			err = terminateOrphanedQEMU(ctx, inst, proc.Signal)
			if err != nil {
				if stopped, _ := waitExit(0); stopped || errors.Is(err, os.ErrProcessDone) {
					return nil
				}
				return err
			}
			stopped, err := waitExit(5 * time.Second)
			if err != nil {
				return err
			}
			if !stopped {
				return unconfirmedStop(inst)
			}
			return nil
		},
	)
}

// QMP may have waited while the original process exited. Check its identity
// again before requesting termination, and signal only that process.
func terminateOrphanedQEMU(ctx context.Context, inst *limatype.Instance, signal func(os.Signal) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !isQEMU(inst.DriverPID, inst.Dir, inst.Name) {
		return unconfirmedStop(inst)
	}
	return signal(syscall.SIGTERM)
}
