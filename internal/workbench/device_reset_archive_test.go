package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/guestprofile"
	"github.com/sylvinus/agent-vm/internal/host"
)

// Model an external state volume. Temporary files published inside a volume
// go through the real os.Rename.
func crossVolumeProfileRename(src, dst string) error {
	if filepath.Base(src) == guestprofile.Filename && filepath.Base(dst) == guestprofile.Filename && filepath.Dir(src) != filepath.Dir(dst) {
		errno := syscall.Errno(syscall.EXDEV)
		if runtime.GOOS == "windows" {
			errno = 17 // ERROR_NOT_SAME_DEVICE
		}
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: errno}
	}
	return os.Rename(src, dst)
}

func TestDeviceResetCrossVolumeRebuildRestoreAndRollback(t *testing.T) {
	for _, failStart := range []bool{false, true} {
		name := "restore"
		if failStart {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			s := testServer(t)
			seedFakeLimaEnvironment(t, s.profile, "OLD-HOST1")
			src := filepath.Join(s.profile, guestprofile.Filename)
			before, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			startFailure := errors.New("failed to start test environment")
			s.deviceReset = deviceResetHooks{
				rename:  crossVolumeProfileRename,
				stopEnv: func() error { return nil },
				startEnv: func(bool) error {
					if failStart {
						return startFailure
					}
					return nil
				},
			}
			err = s.executeRebuildDeviceReset(guestprofile.Options{Hostname: "NEW-HOST2"}, false)
			if failStart {
				if !errors.Is(err, startFailure) {
					t.Fatalf("rebuild = %v, want start failure", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				r := s.loadLastDeviceResetResult()
				if r == nil || r.ArchiveStatus != "retained" || r.ArchiveID == "" || r.ArchivePath != filepath.Join(s.deviceResetArchivesRoot(), r.ArchiveID) {
					t.Fatalf("archive result = %+v", r)
				}
				archived := filepath.Join(r.ArchivePath, guestprofile.Filename)
				assertResetProfileCopy(t, archived, before)
				if err := s.restoreDeviceArchive(r.ArchiveID); err != nil {
					t.Fatal(err)
				}
			}
			assertResetProfileCopy(t, src, before)
		})
	}
}

func assertResetProfileCopy(t *testing.T, path string, want []byte) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("profile data mismatch at %s: %v", path, err)
	}
	if err := host.CheckPrivateFile(path); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("profile permissions at %s: %v, %v", path, info, err)
	}
}

func TestDeviceResetCrossVolumeWriteFailureKeepsSource(t *testing.T) {
	for _, kind := range []string{"publish", "verify", "source_replaced"} {
		t.Run(kind, func(t *testing.T) {
			src := filepath.Join(t.TempDir(), guestprofile.Filename)
			dst := filepath.Join(t.TempDir(), guestprofile.Filename)
			data := []byte("old profile")
			if err := host.CreatePrivateFile(src, data); err != nil {
				t.Fatal(err)
			}
			s := &Server{}
			s.deviceReset.rename = func(oldPath, newPath string) error {
				if oldPath == src {
					return crossVolumeProfileRename(oldPath, newPath)
				}
				if filepath.Dir(oldPath) != filepath.Dir(dst) || newPath != dst {
					t.Fatalf("unexpected publish %s -> %s", oldPath, newPath)
				}
				switch kind {
				case "publish":
					return syscall.ENOSPC
				case "verify":
					if err := os.WriteFile(oldPath, bytes.Repeat([]byte("!"), len(data)), 0600); err != nil {
						t.Fatal(err)
					}
				case "source_replaced":
					if err := os.Remove(src); err != nil {
						t.Fatal(err)
					}
					data = []byte("replacement profile")
					if err := host.CreatePrivateFile(src, data); err != nil {
						t.Fatal(err)
					}
				}
				return os.Rename(oldPath, newPath)
			}
			if err := s.renameResetAsset(src, dst); err == nil {
				t.Fatal("expected profile move to fail")
			}
			assertResetProfileCopy(t, src, data)
			temps, err := filepath.Glob(filepath.Join(filepath.Dir(dst), ".guest-profile-*"))
			if err != nil || len(temps) != 0 {
				t.Fatalf("temporary files = %v, %v", temps, err)
			}
		})
	}
}

func TestDeviceResetArchiveOutcomeInResultAndLog(t *testing.T) {
	for _, outcome := range []string{"retained", "removed_irreversible", "cleanup_failed", "manifest_failed"} {
		t.Run(outcome, func(t *testing.T) {
			s := testServer(t)
			store := diagnostics.New(s.profile)
			previous := diagnostics.Default()
			diagnostics.SetDefault(store)
			t.Cleanup(func() { diagnostics.SetDefault(previous) })

			id := "a1234567"
			archiveDir := filepath.Join(s.deviceResetArchivesRoot(), id)
			if err := host.EnsurePrivateDir(archiveDir); err != nil {
				t.Fatal(err)
			}
			if outcome == "manifest_failed" {
				if err := os.Mkdir(filepath.Join(archiveDir, "manifest.json"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			irreversible := outcome == "removed_irreversible" || outcome == "cleanup_failed"
			err := s.finishDeviceRebuild(deviceResetResult{Irreversible: irreversible, After: deviceResetSummary{RuntimeKind: "vz"}}, archiveDir, deviceResetArchive{ID: id}, func() error {
				if outcome == "cleanup_failed" {
					return syscall.EIO
				}
				return os.RemoveAll(archiveDir)
			})
			if (err != nil) != strings.HasSuffix(outcome, "_failed") {
				t.Fatalf("finish = %v", err)
			}
			r := s.loadLastDeviceResetResult()
			if r == nil || r.ArchiveStatus != outcome || (r.ArchiveID == id) != (outcome == "retained") {
				t.Fatalf("archive result = %+v", r)
			}
			path := filepath.ToSlash(filepath.Join(deviceResetArchivesDir, id))
			if outcome == "removed_irreversible" {
				path = "none"
				archiveDir = ""
			}
			if r.ArchivePath != archiveDir {
				t.Fatalf("archive path = %q, want %q", r.ArchivePath, archiveDir)
			}
			events, err := store.EventsSince(time.Time{}, "device-reset")
			if err != nil || len(events) != 1 || !strings.Contains(events[0].Message, "archive="+path+" archive_status="+outcome) {
				t.Fatalf("archive log = %+v, %v", events, err)
			}
		})
	}
}

func TestDeviceResetFailedRestoreKeepsBothProfiles(t *testing.T) {
	s := testServer(t)
	seedFakeLimaEnvironment(t, s.profile, "OLD-HOST1")
	profile := filepath.Join(s.profile, guestprofile.Filename)
	oldProfile, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	s.deviceReset = deviceResetHooks{
		rename:   crossVolumeProfileRename,
		stopEnv:  func() error { return nil },
		startEnv: func(bool) error { return nil },
	}
	if err := s.executeRebuildDeviceReset(guestprofile.Options{Hostname: "NEW-HOST2"}, false); err != nil {
		t.Fatal(err)
	}
	archive := s.loadLastDeviceResetResult()
	currentProfile, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	var swapDir string
	s.deviceReset.archiveDirSize = func(dir string) int64 {
		// Fail publication of the swap's ready manifest after the last
		// piece from the selected archive has reached the live path.
		swapDir = dir
		path := filepath.Join(dir, "manifest.json")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		return 0
	}
	s.deviceReset.rename = func(src, dst string) error {
		if src == profile && dst == filepath.Join(archive.ArchivePath, guestprofile.Filename) {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: syscall.ENOSPC}
		}
		return crossVolumeProfileRename(src, dst)
	}
	err = s.restoreDeviceArchive(archive.ArchiveID)
	if !errors.Is(err, syscall.ENOSPC) || !strings.Contains(err.Error(), "保存替换环境归档清单失败") {
		t.Fatalf("restore = %v, want both the manifest and rollback errors", err)
	}
	assertResetProfileCopy(t, profile, oldProfile)
	assertResetProfileCopy(t, filepath.Join(swapDir, guestprofile.Filename), currentProfile)
	data, err := os.ReadFile(filepath.Join(archive.ArchivePath, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest deviceResetArchive
	if err := json.Unmarshal(data, &manifest); err != nil || manifest.State != "restoring" {
		t.Fatalf("partially consumed archive = %q, %v", data, err)
	}
}
