//go:build windows

package store

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var replaceFileProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReplaceFileW")
var moveFileExProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("MoveFileExW")

// ReplaceFile atomically installs a flushed temporary file at destination.
// It also handles the EFS-backed user folders used by Windows profiles.
func ReplaceFile(source, destination string) error {
	return retryFileReplacement(func() error { return replaceFileOnce(source, destination) })
}

func retryFileReplacement(attempt func() error) error {
	// A short-lived reader that omitted FILE_SHARE_DELETE can make EFS
	// ReplaceFile report either a sharing violation or 1175. Retry the same
	// safe replacement; never delete the old file to work around the reader.
	deadline := time.Now().Add(1200 * time.Millisecond)
	delay := 10 * time.Millisecond
	for {
		err := attempt()
		if err == nil || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_LOCK_VIOLATION) && !errors.Is(err, windows.ERROR_UNABLE_TO_REMOVE_REPLACED)) {
			return err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("安全替换等待文件读锁释放超时，原文件已保留：%w", err)
		}
		time.Sleep(min(delay, remaining))
		delay = min(delay*2, 80*time.Millisecond)
	}
}

func replaceFileOnce(source, destination string) error {
	sourcePath, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	destinationPath, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	result, _, callErr := replaceFileProc.Call(
		uintptr(unsafe.Pointer(destinationPath)),
		uintptr(unsafe.Pointer(sourcePath)),
		0,
		0,
		0,
		0,
	)
	if result != 0 {
		runtime.KeepAlive(sourcePath)
		runtime.KeepAlive(destinationPath)
		return nil
	}
	runtime.KeepAlive(sourcePath)
	runtime.KeepAlive(destinationPath)
	if errno, ok := callErr.(syscall.Errno); ok && (errno == windows.ERROR_FILE_NOT_FOUND || errno == windows.ERROR_PATH_NOT_FOUND) {
		// First save: there is no old file to replace. EFS-backed user folders can
		// report ERROR_NOT_SAME_DEVICE even for sibling names; COPY_ALLOWED lets
		// Windows complete this initial move. Existing state still uses ReplaceFileW.
		moved, _, moveErr := moveFileExProc.Call(
			uintptr(unsafe.Pointer(sourcePath)),
			uintptr(unsafe.Pointer(destinationPath)),
			0x2,
		)
		runtime.KeepAlive(sourcePath)
		runtime.KeepAlive(destinationPath)
		if moved != 0 {
			return nil
		}
		if moveErr == nil || moveErr == syscall.Errno(0) {
			return syscall.EINVAL
		}
		return errors.Join(fmt.Errorf("ReplaceFileW: %w", callErr), fmt.Errorf("MoveFileExW: %w", moveErr))
	}
	if errno, ok := callErr.(syscall.Errno); ok && (errno == windows.ERROR_ACCESS_DENIED || errno == windows.ERROR_NOT_SAME_DEVICE) {
		// Some EFS user folders refuse ReplaceFileW but expose the files through
		// MoveFileExW. Keep the fully flushed source until Windows confirms success.
		moved, _, moveErr := moveFileExProc.Call(
			uintptr(unsafe.Pointer(sourcePath)),
			uintptr(unsafe.Pointer(destinationPath)),
			0x1|0x2,
		)
		runtime.KeepAlive(sourcePath)
		runtime.KeepAlive(destinationPath)
		if moved != 0 {
			return nil
		}
		if moveErr != nil && moveErr != syscall.Errno(0) {
			return errors.Join(fmt.Errorf("ReplaceFileW: %w", callErr), fmt.Errorf("MoveFileExW: %w", moveErr))
		}
	}
	if callErr == nil || callErr == syscall.Errno(0) {
		return syscall.EINVAL
	}
	return callErr
}
