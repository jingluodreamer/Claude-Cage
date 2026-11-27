// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/lima-vm/lima/v2/pkg/autostart"
	"github.com/lima-vm/lima/v2/pkg/driver/external/server"
	hostagentevents "github.com/lima-vm/lima/v2/pkg/hostagent/events"
	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
	"github.com/lima-vm/lima/v2/pkg/osutil"
	"github.com/lima-vm/lima/v2/pkg/store"
)

func StopGracefully(ctx context.Context, inst *limatype.Instance, isRestart bool) error {
	if inst.Status != limatype.StatusRunning {
		if isRestart {
			logrus.Warn("The instance is not running, continuing with the restart")
			return nil
		}
		return fmt.Errorf("expected status %#q, got %#q (maybe use `limactl stop -f`?)", limatype.StatusRunning, inst.Status)
	}

	begin := time.Now() // used for logrus propagation
	if requested, err := autostart.RequestStop(ctx, inst); err != nil && !errors.Is(err, autostart.ErrNotSupported) {
		return fmt.Errorf("failed to request stop via autostart manager: %w", err)
	} else if !requested {
		logrus.Infof("Sending SIGINT to hostagent process %d", inst.HostAgentPID)
		if err := osutil.SysKill(inst.HostAgentPID, osutil.SigInt); err != nil {
			logrus.Error(err)
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute+10*time.Second)
	// The hostagent can lose its event log during shutdown. Keep forwarding
	// diagnostics, but only the instance inspection can confirm a clean stop.
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		err := hostagentevents.Watch(ctx, filepath.Join(inst.Dir, filenames.HostAgentStdoutLog),
			filepath.Join(inst.Dir, filenames.HostAgentStderrLog), begin, true, func(ev hostagentevents.Event) bool {
				if len(ev.Status.Errors) > 0 {
					logrus.Errorf("%+v", ev.Status.Errors)
				}
				return ev.Status.Exiting
			})
		if err != nil {
			logrus.WithError(err).Debug("Stopped following hostagent logs")
		}
	}()
	defer func() {
		cancel()
		<-watchDone
	}()
	return waitForInstanceShutdown(ctx, inst.Name, store.Inspect, 500*time.Millisecond)
}

func waitForInstanceShutdown(ctx context.Context, name string, inspect func(context.Context, string) (*limatype.Instance, error), interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		inst, err := inspect(ctx, name)
		if err != nil {
			return fmt.Errorf("failed to confirm shutdown of %q: %w", name, err)
		}
		if inst.Status == limatype.StatusStopped && inst.HostAgentPID == 0 && inst.DriverPID == 0 {
			logrus.Infof("The instance %s has shut down", name)
			return nil
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			return fmt.Errorf("shutdown of %q unconfirmed (status=%s, hostagent PID=%d, driver PID=%d): %w",
				name, inst.Status, inst.HostAgentPID, inst.DriverPID, errors.Join(ctx.Err(), errors.Join(inst.Errors...)))
		}
	}
}

func StopForcibly(inst *limatype.Instance) {
	if inst.DriverPID > 0 {
		logrus.Infof("Sending SIGKILL to the %s driver process %d", inst.VMType, inst.DriverPID)
		if err := osutil.SysKill(inst.DriverPID, osutil.SigKill); err != nil {
			logrus.Error(err)
		}
	} else {
		logrus.Infof("The %s driver process seems already stopped", inst.VMType)
	}

	// Force kill external driver server processes and clean up sockets.
	server.Stop(inst.Dir, true)

	for _, d := range inst.AdditionalDisks {
		diskName := d.Name
		disk, err := store.InspectDisk(diskName, d.FSType)
		if err != nil {
			logrus.Warnf("Disk %#q does not exist", diskName)
			continue
		}
		if err := disk.Unlock(); err != nil {
			logrus.Warnf("Failed to unlock disk %#q. To use, run `limactl disk unlock %v`", diskName, diskName)
		}
	}

	if inst.HostAgentPID > 0 {
		logrus.Infof("Sending SIGKILL to the host agent process %d", inst.HostAgentPID)
		if err := osutil.SysKill(inst.HostAgentPID, osutil.SigKill); err != nil {
			logrus.Error(err)
		}
	} else {
		logrus.Info("The host agent process seems already stopped")
	}

	globPatterns := strings.ReplaceAll(strings.Join(filenames.TmpFileSuffixes, " "), ".", "*.")
	logrus.Infof("Removing %s under %#q", globPatterns, inst.Dir)

	fi, err := os.ReadDir(inst.Dir)
	if err != nil {
		logrus.Error(err)
		return
	}
	for _, f := range fi {
		path := filepath.Join(inst.Dir, f.Name())
		for _, suffix := range filenames.TmpFileSuffixes {
			if strings.HasSuffix(path, suffix) {
				logrus.Infof("Removing %#q", path)
				if err := os.Remove(path); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						logrus.Debug(err.Error())
					} else {
						logrus.Error(err)
					}
				}
			}
		}
	}
}
