package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/sylvinus/agent-vm/internal/containerenv"
	"github.com/sylvinus/agent-vm/internal/guestprofile"
)

func TestRebuildDefersRollbackUntilReplacementStopped(t *testing.T) {
	s := testServer(t)
	_, instDir, _ := seedFakeLimaEnvironment(t, s.profile, "KEEP-BOX1")
	startErr := errors.New("replacement did not finish setup")
	stopErr := errors.New("hostagent still running")
	stops := 0
	s.deviceReset = deviceResetHooks{
		stopEnv: func() error {
			stops++
			if stops == 2 {
				return stopErr
			}
			return nil
		},
		startEnv: func(bool) error {
			if err := os.MkdirAll(instDir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(instDir, "marker.txt"), []byte("replacement"), 0600); err != nil {
				t.Fatal(err)
			}
			return startErr
		},
	}
	err := s.executeRebuildDeviceReset(guestprofile.Options{}, true)
	if !errors.Is(err, startErr) || !errors.Is(err, stopErr) {
		t.Fatalf("missing rebuild or stop cause: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(instDir, "marker.txt"))
	if err != nil || string(marker) != "replacement" {
		t.Fatalf("replacement disk changed: %q, %v", marker, err)
	}
	archives, err := filepath.Glob(filepath.Join(s.deviceResetArchivesRoot(), "*", "manifest.json"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("missing staging manifest: %v, %v", archives, err)
	}
	marker, err = os.ReadFile(filepath.Join(filepath.Dir(archives[0]), "lima-instance", "marker.txt"))
	if err != nil || !strings.HasPrefix(string(marker), "old-disk-") {
		t.Fatalf("old disk changed: %q, %v", marker, err)
	}
}

func TestRebuildRejectsLiveBaseWithStoppedWorkVM(t *testing.T) {
	s := testServer(t)
	_, _, baseDir := seedFakeLimaEnvironment(t, s.profile, "KEEP-BOX1")
	if err := os.WriteFile(filepath.Join(baseDir, "vz.pid"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		t.Fatal(err)
	}
	s.deviceReset = deviceResetHooks{stopEnv: func() error { return nil }}
	archiveID := "1234deadbeef"
	manifest := filepath.Join(s.deviceResetArchivesRoot(), archiveID, "manifest.json")
	if err := writePrivate(manifest, deviceResetArchive{ID: archiveID, State: "ready", RuntimeKind: "vz"}); err != nil {
		t.Fatal(err)
	}
	if err := s.restoreDeviceArchive(archiveID); err == nil {
		t.Fatal("restore continued while the base driver was alive")
	}
	if err := s.executeRebuildDeviceReset(guestprofile.Options{}, true); err == nil {
		t.Fatal("reset continued while the base driver was alive")
	}
	if _, err := os.Stat(filepath.Join(baseDir, "marker.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestContainerRebuildRetainsProfileOnUnconfirmedRollbackStop(t *testing.T) {
	s := testServer(t)
	config := containerenv.Config{Engine: "podman", Executable: filepath.Join(t.TempDir(), "unavailable-engine"), Image: "sha256:" + strings.Repeat("a", 64), CPUs: 1, MemoryBytes: 1 << 30}
	if err := writePrivate(filepath.Join(s.profile, "container.json"), config); err != nil {
		t.Fatal(err)
	}
	profile, err := guestprofile.New(guestprofile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := guestprofile.Replace(s.profile, profile); err != nil {
		t.Fatal(err)
	}
	manifest := deviceResetArchive{ID: "1234deadbeef", State: "staging", RuntimeKind: "container"}
	dir := filepath.Join(s.deviceResetArchivesRoot(), manifest.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	stopErr := errors.New("container state unavailable")
	s.deviceReset.stopEnv = func() error { return stopErr }
	err = s.executeContainerRebuild(t.Context(), profile, deviceResetSummary{}, dir, manifest, true)
	if !errors.Is(err, stopErr) {
		t.Fatalf("rollback omitted stop cause: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "guest-profile.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
}
