package cage

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRecoveryRebuildPreservesExternalLinkWithLiveDriver(t *testing.T) {
	profile, root := newStorageFixture(t)
	target := filepath.Join(root, "external")
	writeStorageFixture(t, filepath.Join(target, "lima", "guest", "vz.pid"), []byte(strconv.Itoa(os.Getpid())))
	anchor := storageAnchor(profile)
	if err := os.Symlink(target, anchor); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	writeStorageFixture(t, filepath.Join(profile, pendingFile), []byte("pending"))
	if err := ResetBrokenStorageForRebuild(profile); err == nil || !strings.Contains(err.Error(), "guest") {
		t.Fatalf("unconfirmed stop allowed detach: %v", err)
	}
	if link, err := os.Readlink(anchor); err != nil || link != target {
		t.Fatalf("storage link changed: %q, %v", link, err)
	}
	if b, err := os.ReadFile(filepath.Join(profile, pendingFile)); err != nil || string(b) != "pending" {
		t.Fatalf("journal changed: %q, %v", b, err)
	}
}

func TestConfirmStorageStoppedRejectsUnavailableExternalState(t *testing.T) {
	profile, root := newStorageFixture(t)
	if err := os.Symlink(filepath.Join(root, "detached"), storageAnchor(profile)); err != nil {
		t.Skipf("cannot create a directory symlink: %v", err)
	}
	if err := ConfirmStorageStopped(profile); err == nil {
		t.Fatal("an inaccessible storage link was treated as a stopped VM")
	}
}
