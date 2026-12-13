package network

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"

	"rain/internal/platform"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

const inventoryArg = "--rain-read-adapter-inventory"

// WMI calls can block inside a provider. Run the fixed local query under the
// existing child job and stop it before the interface verification deadline.
func refreshAdapterInventory(ctx context.Context) {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	limit, ok := ctx.Deadline()
	if !ok {
		return
	}
	end := limit.Add(-200 * time.Millisecond)
	if time.Until(end) <= 0 {
		return
	}
	query, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	cmd := exec.CommandContext(query, exe, inventoryArg)
	platform.HideCommand(cmd)
	// Presence is always rechecked via IP Helper, even if the query failed.
	_, _ = platform.OwnedCombinedOutput(cmd)
}

// HandleAdapterInventory handles only the no-argument worker before UI startup.
func HandleAdapterInventory(args []string) bool {
	if len(args) != 1 || args[0] != inventoryArg {
		return false
	}
	if !readAdapterInventory() {
		os.Exit(1)
	}
	return true
}

func readAdapterInventory() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && !errors.Is(err, syscall.Errno(windows.S_FALSE)) {
		return false
	}
	defer windows.CoUninitialize()
	obj, err := oleutil.CreateObject("WbemScripting.SWbemLocator")
	if err != nil {
		return false
	}
	defer obj.Release()
	locator, err := obj.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return false
	}
	defer locator.Release()
	service, err := oleutil.CallMethod(locator, "ConnectServer", ".", `root\StandardCimv2`)
	if err != nil || service == nil {
		return false
	}
	defer service.Clear()
	if service.ToIDispatch() == nil {
		return false
	}
	rows, err := oleutil.CallMethod(service.ToIDispatch(), "ExecQuery", "SELECT InterfaceGuid FROM MSFT_NetAdapter")
	if err != nil || rows == nil {
		return false
	}
	defer rows.Clear()
	if rows.ToIDispatch() == nil {
		return false
	}
	// Force completion of a semi-synchronous enumeration. No adapter is changed.
	count, err := oleutil.GetProperty(rows.ToIDispatch(), "Count")
	if err != nil || count == nil {
		return false
	}
	defer count.Clear()
	return true
}
