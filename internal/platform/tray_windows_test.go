//go:build windows

package platform

import (
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestTrayPlacementFitsNegativeAndScaledMonitorBounds(t *testing.T) {
	work := trayRect{-1920, -200, 0, 880}
	for _, point := range []trayPoint{{-10, 870}, {-1919, -199}, {-100, 500}, {-3000, 1000}} {
		x, y := fitTrayMenu(point.X, point.Y, 192, 120, work)
		if x < work.Left || y < work.Top || x+192 > work.Right || y+120 > work.Bottom {
			t.Fatalf("menu outside work area at %v", point)
		}
	}
	if (&Tray{scale: 1.5}).row(0) != -1 || (&Tray{scale: 1.5}).row(12) != 0 || (&Tray{scale: 1.5}).row(60) != 1 || (&Tray{scale: 1.5}).row(108) != -1 {
		t.Fatal("menu hit targets did not scale")
	}
}

func TestTrayNativeHiddenLifecycleAndCallbacks(t *testing.T) {
	icon, err := os.ReadFile(filepath.Join("..", "rainui", "assets", "Rain.ico"))
	if err != nil {
		t.Fatal(err)
	}
	tray, err := NewTray(icon)
	if err != nil {
		t.Fatal(err)
	}
	hwnd := tray.hwnd.Load()
	visible, _, _ := trayUser32.NewProc("IsWindowVisible").Call(hwnd)
	if visible != 0 {
		tray.Close()
		t.Fatal("tray lifecycle showed a popup")
	}
	if !applyTrayRoundRegion(hwnd, 128, 80, 1) {
		tray.Close()
		t.Fatal("rounded window region failed")
	}
	region, _, _ := trayGDI32.NewProc("CreateRectRgn").Call(0, 0, 0, 0)
	defer trayGDI32.NewProc("DeleteObject").Call(region)
	regionType, _, _ := trayUser32.NewProc("GetWindowRgn").Call(hwnd, region)
	corner, _, _ := trayGDI32.NewProc("PtInRegion").Call(region, 0, 0)
	center, _, _ := trayGDI32.NewProc("PtInRegion").Call(region, 64, 40)
	if regionType == 0 || corner != 0 || center == 0 {
		tray.Close()
		t.Fatal("native region retained square opaque corners")
	}
	trayUser32.NewProc("PostMessageW").Call(hwnd, trayCallback, 0, 0x0400)
	select {
	case event := <-tray.Events():
		if event != TrayOpen {
			t.Fatal("open callback missing")
		}
	case <-time.After(time.Second):
		tray.Close()
		t.Fatal("callback did not reach owning UI channel")
	}
	trayUser32.NewProc("PostMessageW").Call(hwnd, 0x0100, 0x1b, 0)
	tray.Close()
	assertNativeOwnerReleased(t, &tray.owner)
	isWindow, _, _ := trayUser32.NewProc("IsWindow").Call(hwnd)
	if isWindow != 0 || tray.hwnd.Load() != 0 {
		t.Fatal("tray window survived exit")
	}
	if trayActive.Load() == hwnd {
		t.Fatal("active menu survived exit")
	}
	// Close is idempotent and does not strand the owner thread.
	tray.Close()
}

func TestTrayRejectsInvalidIconWithoutLeakingOwnerThread(t *testing.T) {
	if tray, err := NewTray([]byte("bad icon")); err == nil || tray != nil {
		t.Fatal("invalid icon accepted")
	}
}

func TestTrayRepeatedHiddenLifecycleDoesNotLeakGDIOrUSERObjects(t *testing.T) {
	// GetGuiResources itself enters USER on the observer thread. Keep that
	// observer fixed, while leaving all window-owner scheduling unconstrained.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	icon, err := os.ReadFile(filepath.Join("..", "rainui", "assets", "Rain.ico"))
	if err != nil {
		t.Fatal(err)
	}
	// The window class is process-wide and intentionally registered once.
	first, err := NewTray(icon)
	if err != nil {
		t.Fatal(err)
	}
	first.Close()
	assertNativeOwnerReleased(t, &first.owner)
	process := uintptr(windows.CurrentProcess())
	beforeGDI, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 0)
	beforeUSER, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 1)
	for range 20 {
		tray, err := NewTray(icon)
		if err != nil {
			t.Fatal(err)
		}
		hwnd := tray.hwnd.Load()
		// Concurrent callers must all wait for the same native termination,
		// without double-closing the real thread handle.
		var closeWait sync.WaitGroup
		for range 4 {
			closeWait.Go(tray.Close)
		}
		closeWait.Wait()
		assertNativeOwnerReleased(t, &tray.owner)
		_, registered := trayWindows.Load(hwnd)
		if tray.hwnd.Load() != 0 || tray.icon != 0 || tray.hook != 0 || registered || trayActive.Load() == hwnd {
			t.Fatal("tray retained native state after thread termination")
		}
	}
	afterGDI, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 0)
	afterUSER, _, _ := trayUser32.NewProc("GetGuiResources").Call(process, 1)
	t.Logf("20 joined native owners: GDI %d->%d USER %d->%d", beforeGDI, afterGDI, beforeUSER, afterUSER)
	if afterGDI > beforeGDI || afterUSER > beforeUSER {
		t.Fatalf("native objects grew GDI %d->%d USER %d->%d", beforeGDI, afterGDI, beforeUSER, afterUSER)
	}
}
