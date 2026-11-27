package workbench

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/sylvinus/agent-vm/internal/diagnostics"
	"github.com/sylvinus/agent-vm/internal/durable"
	"github.com/sylvinus/agent-vm/internal/guestprofile"
	"github.com/sylvinus/agent-vm/internal/host"
)

const deviceResetArchivesDir = "state/device-reset-archives"

// Only the guest profile lives outside state. Instance trees, templates, and
// markers must still use a rename on the environment's own filesystem.
func (s *Server) renameResetAsset(src, dst string) error {
	rename := s.deviceReset.rename
	if rename == nil {
		rename = os.Rename
	}
	err := rename(src, dst)
	// Windows reports Win32 ERROR_NOT_SAME_DEVICE for a cross-volume rename.
	const windowsNotSameDevice = syscall.Errno(17)
	crossVolume := errors.Is(err, syscall.EXDEV) || runtime.GOOS == "windows" && errors.Is(err, windowsNotSameDevice)
	if !crossVolume || filepath.Base(src) != guestprofile.Filename || filepath.Base(dst) != guestprofile.Filename {
		return err
	}

	if err := host.CheckPrivateFile(src); err != nil {
		return err
	}
	source, err := os.Open(src)
	if err != nil {
		return err
	}
	defer source.Close()
	original, err := source.Stat()
	if err != nil {
		return err
	}

	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".guest-profile-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	err = host.ProtectFile(tmp.Name())
	if err == nil {
		err = host.CheckPrivateFile(tmp.Name())
	}
	if err == nil {
		_, err = io.Copy(io.MultiWriter(tmp, hash), source)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := source.Close(); err != nil {
		return err
	}
	if err := rename(tmp.Name(), dst); err != nil {
		return err
	}
	if err := durable.SyncDir(dir); err != nil {
		return err
	}
	written, err := os.Open(dst)
	if err != nil {
		return err
	}
	check := sha256.New()
	n, err := io.Copy(check, written)
	if closeErr := written.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if n != original.Size() || !bytes.Equal(hash.Sum(nil), check.Sum(nil)) {
		return errors.New("客机配置归档写入校验失败，已保留源文件")
	}
	current, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) || current.Size() != n || !current.ModTime().Equal(original.ModTime()) {
		return errors.New("搬迁期间客机配置发生变化，已保留源文件")
	}
	return os.Remove(src)
}

func (s *Server) finishDeviceRebuild(result deviceResetResult, archiveDir string, manifest deviceResetArchive, removeArchive func() error) error {
	result.Mode = "rebuild"
	result.CompletedAt = time.Now().Unix()
	result.OSRotated = true
	for _, target := range defaultDeviceResetTargets() {
		result.CleanedItems = append(result.CleanedItems, target.ID)
	}

	var archiveErr error
	result.ArchivePath = archiveDir
	logPath := filepath.ToSlash(filepath.Join(deviceResetArchivesDir, manifest.ID))
	if result.Irreversible {
		s.setMessage("新机已验证就绪，正在彻底清理旧环境归档…")
		if err := removeArchive(); err != nil {
			result.ArchiveStatus = "cleanup_failed"
			archiveErr = fmt.Errorf("新机已重建，清理旧环境归档失败（%s）：%w", logPath, err)
		} else {
			result.ArchiveStatus = "removed_irreversible"
			result.ArchivePath = ""
			logPath = "none"
		}
	} else {
		manifest.State = "ready"
		manifest.Bytes = s.measureDirBytes(archiveDir)
		if err := writePrivate(filepath.Join(archiveDir, "manifest.json"), manifest); err != nil {
			result.ArchiveStatus = "manifest_failed"
			archiveErr = fmt.Errorf("新机已重建，保存旧环境归档清单失败（%s）：%w", logPath, err)
		} else {
			result.ArchiveStatus = "retained"
			result.ArchiveID = manifest.ID
		}
	}

	logMessage := fmt.Sprintf("rebuild completed runtime=%s irreversible=%v archive=%s archive_status=%s", result.After.RuntimeKind, result.Irreversible, logPath, result.ArchiveStatus)
	if archiveErr != nil {
		diagnostics.Log("warn", "device-reset", logMessage+" error="+archiveErr.Error())
	} else {
		diagnostics.Log("info", "device-reset", logMessage)
	}
	if err := s.saveLastDeviceResetResult(&result); err != nil {
		return errors.Join(archiveErr, fmt.Errorf("保存重建结果失败（%s）：%w", logPath, err))
	}
	return archiveErr
}
