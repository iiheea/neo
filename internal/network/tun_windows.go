//go:build windows

package network

import (
	"context"
	"crypto/md5"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	locateDeviceNode = windows.NewLazySystemDLL("cfgmgr32.dll").NewProc("CM_Locate_DevNodeW")
	consoleDLL       = windows.NewLazySystemDLL("kernel32.dll")
	consoleAttach    = consoleDLL.NewProc("AttachConsole")
	consoleFree      = consoleDLL.NewProc("FreeConsole")
	consoleBreak     = consoleDLL.NewProc("GenerateConsoleCtrlEvent")
	consoleMu        sync.Mutex
)

func configureBridgeCommand(cmd *exec.Cmd) {
	// Only this child owns the process group. Hide its console while keeping
	// the Windows shutdown channel, which CREATE_NO_WINDOW would discard.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

func requestBridgeShutdown(cmd *exec.Cmd) bool {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 || cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NEW_PROCESS_GROUP == 0 {
		return false
	}
	consoleMu.Lock()
	defer consoleMu.Unlock()
	group := uintptr(cmd.Process.Pid)
	// A GUI parent normally has no console. Never detach an existing one and
	// never broadcast to group zero, including when the child has exited.
	attached, _, err := consoleAttach.Call(group)
	if attached != 0 {
		defer consoleFree.Call()
	} else if err != windows.ERROR_ACCESS_DENIED {
		return false
	}
	ok, _, _ := consoleBreak.Call(syscall.CTRL_BREAK_EVENT, group)
	return ok != 0
}

func adapterGUID(name string) (string, error) {
	id, _, err := lookupTUNIdentity(name, "")
	return id, err
}

// TUNAdapterPresent includes interfaces that lost their IPv4 binding. A
// replacement under the same name must never count as successful cleanup.
func TUNAdapterPresent(name, expected string) (bool, error) {
	id, _, err := lookupTUNIdentity(name, expected)
	if err != nil || id == "" {
		return false, err
	}
	if !sameAdapterID(id, expected) {
		return false, fmt.Errorf("TUN 网卡标识已变化，未更改该网卡")
	}
	return true, nil
}

// Resolve identity and readiness from the same Windows snapshot. Teardown
// must still find an interface after its address and DNS have gone away.
func lookupStartingTUNAdapter(name string) (string, bool, error) {
	return readTUNSnapshot(name, "", removedWintunDevice)
}

func lookupTUNIdentity(name, expected string) (string, bool, error) {
	return readTUNSnapshot(name, expected, nil)
}

func readTUNSnapshot(name, expected string, removed func(string) bool) (string, bool, error) {
	size := uint32(16 << 10)
	flags := uint32(windows.GAA_FLAG_INCLUDE_ALL_INTERFACES)
	if removed != nil {
		flags |= windows.GAA_FLAG_INCLUDE_GATEWAYS
	}
	for attempts := 0; attempts < 4; attempts++ {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, flags, 0, first, &size)
		if errors.Is(err, windows.ERROR_BUFFER_OVERFLOW) {
			continue
		}
		if err != nil {
			return "", false, err
		}
		return matchTUNSnapshot(first, name, expected, removed)
	}
	return "", false, fmt.Errorf("网卡信息变化过快，未能确认 TUN 网卡")
}

// A rename is not removal. Preserve the lease without touching either a
// renamed adapter or a replacement that inherited the original name.
func matchTUNIdentity(first *windows.IpAdapterAddresses, name, expected string) (string, bool, error) {
	return matchTUNSnapshot(first, name, expected, nil)
}

func matchTUNSnapshot(first *windows.IpAdapterAddresses, name, expected string, removed func(string) bool) (string, bool, error) {
	var found *windows.IpAdapterAddresses
	for a := first; a != nil; a = a.Next {
		named := strings.EqualFold(windows.UTF16PtrToString(a.FriendlyName), name)
		if !named && expected == "" {
			continue
		}
		id := windows.BytePtrToString(a.AdapterName)
		if !named {
			if strings.EqualFold(strings.Trim(id, "{}"), strings.Trim(expected, "{}")) && sameAdapterID(id, expected) {
				return "", false, fmt.Errorf("Rain TUN 网卡名称已变化，未更改该网卡")
			}
			continue
		}
		if id == "" || expected != "" && !sameAdapterID(id, expected) {
			return "", false, fmt.Errorf("Rain TUN 网卡标识已变化，未更改该网卡")
		}
		if found != nil {
			return "", false, fmt.Errorf("同名 TUN 网卡不唯一，未更改网络")
		}
		found = a
	}
	if found == nil {
		return "", false, nil
	}
	id := windows.BytePtrToString(found.AdapterName)
	// IP Helper may retain yesterday's disconnected row after PnP removal.
	// Never claim it for a new lease or hide it from a teardown audit.
	if removed != nil && expected == "" && found.OperStatus == windows.IfOperStatusDown &&
		found.FirstUnicastAddress == nil && found.FirstDnsServerAddress == nil &&
		found.FirstGatewayAddress == nil && singTUNIdentity(name, id) && removed(id) {
		return "", false, nil
	}
	return id, tunIPv4Ready(found), nil
}

// Match the Windows GUID layout of sing-tun's generateGUIDByDeviceName.
// MD5 is the driver's naming convention, not a security or ownership proof.
func singTUNIdentity(name, id string) bool {
	if !strings.HasPrefix(name, TUNName+"-") {
		return false
	}
	guid, err := windows.GUIDFromString(id)
	if err != nil {
		return false
	}
	h := md5.New()
	if _, err := h.Write([]byte("wintun" + name)); err != nil {
		return false
	}
	b := h.Sum(nil)
	return guid.Data1 == binary.LittleEndian.Uint32(b) && guid.Data2 == binary.LittleEndian.Uint16(b[4:]) &&
		guid.Data3 == binary.LittleEndian.Uint16(b[6:]) && guid.Data4 == [8]byte(b[8:])
}

// Require a known Wintun instance, then recheck without the phantom flag.
// An unknown device or any other API error must keep the collision guard.
func removedWintunDevice(id string) bool {
	instance, err := windows.UTF16PtrFromString(`SWD\Wintun\` + id)
	if err != nil || locateDeviceNode.Find() != nil {
		return false
	}
	const locatePhantom = 1
	var dev windows.DEVINST
	locate := func(flags uintptr) windows.CONFIGRET {
		ret, _, _ := locateDeviceNode.Call(uintptr(unsafe.Pointer(&dev)), uintptr(unsafe.Pointer(instance)), flags)
		return windows.CONFIGRET(ret)
	}
	return locate(locatePhantom) == windows.CR_SUCCESS && locate(0) == windows.CR_NO_SUCH_DEVNODE
}

func tunIPv4Ready(a *windows.IpAdapterAddresses) bool {
	if a == nil || a.OperStatus != windows.IfOperStatusUp {
		return false
	}
	for u := a.FirstUnicastAddress; u != nil; u = u.Next {
		if u.Address.Sockaddr == nil || !u.Address.IP().Equal(net.IPv4(172, 19, 8, 1)) {
			continue
		}
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			if d.Address.Sockaddr != nil && d.Address.IP().Equal(net.IPv4(172, 19, 8, 2)) {
				return true
			}
		}
		return false
	}
	return false
}

func sameAdapterID(a, b string) bool {
	left, err := windows.GUIDFromString("{" + strings.Trim(a, "{}") + "}")
	if err != nil || left == (windows.GUID{}) {
		return false
	}
	right, err := windows.GUIDFromString("{" + strings.Trim(b, "{}") + "}")
	return err == nil && left == right
}

// Wintun normally removes the session adapter when the last process handle
// closes. If Windows retains it, remove only the GUID of the Rain-TUN adapter
// created after Start's pre-existing-adapter check. Never remove drivers or
// enumerate by loose names such as "tun".
func cleanupOwnedTUN(ctx context.Context, name, expectedGUID string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// The bridge may fail before any adapter is observed. A pre-existing
	// phantom is not ours to remove, and must not strand the initial lease.
	if expectedGUID == "" {
		id, _, err := lookupStartingTUNAdapter(name)
		if err != nil || id == "" {
			return err
		}
		return fmt.Errorf("未确认 TUN 网卡归属，未更改该网卡")
	}
	guid, _, err := lookupTUNIdentity(name, expectedGUID)
	if err != nil || guid == "" {
		return err
	}
	if !sameAdapterID(guid, expectedGUID) {
		return fmt.Errorf("Rain TUN 网卡标识已变化，未更改该网卡")
	}
	classGUID, err := windows.GUIDFromString("{4d36e972-e325-11ce-bfc1-08002be10318}")
	if err != nil {
		return err
	}
	// A stopped Wintun adapter can be non-present but retain its interface.
	devices, err := windows.SetupDiGetClassDevsEx(&classGUID, "", 0, 0, 0, "")
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			devices.Close()
		}
	}()
	for index := 0; ; index++ {
		device, e := devices.EnumDeviceInfo(index)
		if errors.Is(e, windows.ERROR_NO_MORE_ITEMS) {
			break
		}
		if e != nil {
			return e
		}
		key, e := devices.OpenDevRegKey(device, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DRV, registry.QUERY_VALUE)
		if e != nil {
			continue
		}
		id, _, e := registry.Key(key).GetStringValue("NetCfgInstanceId")
		component, _, componentErr := registry.Key(key).GetStringValue("ComponentId")
		registry.Key(key).Close()
		if e != nil || !sameAdapterID(id, guid) {
			continue
		}
		if componentErr != nil || !strings.EqualFold(component, "wintun") {
			return fmt.Errorf("TUN 网卡类型无法确认，未更改该网卡")
		}
		current, _, e := lookupTUNIdentity(name, expectedGUID)
		if e != nil || current == "" {
			return e
		}
		if !sameAdapterID(current, expectedGUID) {
			return fmt.Errorf("TUN 网卡已替换，未更改该网卡")
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = devices.CallClassInstaller(windows.DIF_REMOVE, device); err != nil {
			return fmt.Errorf("Rain TUN 网卡清理失败：%w", err)
		}
		// A device information set can keep the removed interface alive. Do
		// not poll the adapter table until the last SetupAPI reference closes.
		if err = devices.Close(); err != nil {
			return err
		}
		closed = true
		return waitForTUNRemoval(ctx, name, expectedGUID, TUNAdapterPresent, refreshAdapterInventory)
	}
	// A graceful bridge exit can remove the PnP device before IP Helper
	// publishes the matching interface removal. Verify both paths identically.
	if err = devices.Close(); err != nil {
		return err
	}
	closed = true
	return waitForTUNRemoval(ctx, name, expectedGUID, TUNAdapterPresent, refreshAdapterInventory)
}

func waitForTUNRemoval(ctx context.Context, name, expectedGUID string, present func(string, string) (bool, error), refresh func(context.Context)) error {
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	refreshAt := time.Now().Add(150 * time.Millisecond)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := deadline.Err(); err != nil {
			return fmt.Errorf("Rain TUN 网卡仍存在：%w", err)
		}
		still, err := present(name, expectedGUID)
		if deadline.Err() != nil {
			return fmt.Errorf("Rain TUN 网卡仍存在：%w", deadline.Err())
		}
		if err != nil || !still {
			return err
		}
		// A long-lived Wintun session can leave a Down row in IP Helper
		// after PnP, addresses and routes are gone. Ask the local adapter
		// provider to enumerate once, then require actual absence as usual.
		if refresh != nil && !time.Now().Before(refreshAt) {
			refresh(deadline)
			refresh = nil
			continue
		}
		select {
		case <-deadline.Done():
			return fmt.Errorf("Rain TUN 网卡仍存在：%w", deadline.Err())
		case <-tick.C:
		}
	}
}
