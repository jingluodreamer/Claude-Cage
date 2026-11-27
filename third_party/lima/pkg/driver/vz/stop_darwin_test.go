//go:build darwin && !no_vz

// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package vz

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/limatype"
	"github.com/lima-vm/lima/v2/pkg/limatype/filenames"
)

func TestWaitForStopped(t *testing.T) {
	l := &LimaVzDriver{
		machine:  &virtualMachineWrapper{stopped: make(chan struct{})},
		Instance: &limatype.Instance{Dir: t.TempDir(), Config: &limatype.LimaYAML{VMType: new(limatype.VZ)}},
	}
	pid := filepath.Join(l.Instance.Dir, filenames.PIDFile(limatype.VZ))
	if err := os.WriteFile(pid, []byte("42"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.waitForStopped(time.Millisecond); err == nil || !strings.Contains(err.Error(), "timeout") {
		t.Fatalf("unconfirmed stop: %v", err)
	}
	if _, err := os.Stat(pid); err != nil {
		t.Fatal(err)
	}
	close(l.machine.stopped)
	if err := l.waitForStopped(0); err != nil {
		t.Fatalf("stopped at deadline: %v", err)
	}
	// A retry after the stopped event needs neither SSH nor a live VZ machine.
	if err := l.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pid); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("owner record after confirmed stop: %v", err)
	}
}
