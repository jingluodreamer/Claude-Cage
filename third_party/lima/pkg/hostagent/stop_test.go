// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package hostagent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver"
)

type retryStopDriver struct {
	driver.Driver
	first chan struct{}
	calls int
}

func (*retryStopDriver) Info(context.Context) driver.Info { return driver.Info{Name: "vz"} }

func (d *retryStopDriver) Stop(context.Context) error {
	d.calls++
	if d.calls == 1 {
		close(d.first)
		return errors.New("guest has not stopped")
	}
	return nil
}

func TestVZTimeoutKeepsHostagentUntilStopConfirmed(t *testing.T) {
	for _, notify := range []string{"retry", "driver stopped"} {
		t.Run(notify, func(t *testing.T) {
			d := &retryStopDriver{first: make(chan struct{})}
			a := &HostAgent{driver: d, signalCh: make(chan os.Signal, 1)}
			driverEvent := make(chan error, 1)
			done := make(chan error, 1)
			go func() { done <- a.stopDriver(t.Context(), driverEvent) }()
			<-d.first
			select {
			case err := <-done:
				t.Fatalf("owner returned before confirmation: %v", err)
			default:
			}
			if notify == "retry" {
				a.signalCh <- os.Interrupt
			} else {
				driverEvent <- nil
			}
			select {
			case err := <-done:
				if err != nil || d.calls != 2 {
					t.Fatalf("stop confirmation: calls=%d err=%v", d.calls, err)
				}
			case <-time.After(time.Second):
				t.Fatal("owner did not handle the shutdown notification")
			}
		})
	}
}
