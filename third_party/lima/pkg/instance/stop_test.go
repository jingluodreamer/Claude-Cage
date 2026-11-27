// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package instance

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestShutdownRequiresObservedStoppedState(t *testing.T) {
	states := []limatype.Instance{
		{Status: limatype.StatusBroken}, // hostagent socket closed while the driver exits
		{Status: limatype.StatusStopped, DriverPID: 12},
		{Status: limatype.StatusStopped, HostAgentPID: 14},
		{Status: limatype.StatusStopped},
	}
	var inspections int
	inspect := func(context.Context, string) (*limatype.Instance, error) {
		if inspections == len(states) {
			t.Fatal("stop confirmation kept polling after both owners exited")
		}
		inst := &states[inspections]
		inspections++
		return inst, nil
	}
	if err := waitForInstanceShutdown(t.Context(), "guest", inspect, time.Millisecond); err != nil || inspections != len(states) {
		t.Fatalf("missing exiting event: inspections=%d err=%v", inspections, err)
	}
	socketErr := errors.New("hostagent socket unavailable")
	inspect = func(context.Context, string) (*limatype.Instance, error) {
		return &limatype.Instance{Status: limatype.StatusBroken, DriverPID: 15, Errors: []error{socketErr}}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := waitForInstanceShutdown(ctx, "guest", inspect, time.Hour)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, socketErr) || !strings.Contains(err.Error(), "driver PID=15") {
		t.Fatalf("unconfirmed stop lost state: %v", err)
	}
}
