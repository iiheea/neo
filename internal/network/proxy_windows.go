//go:build windows

package network

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"rain/internal/store"
)

const internetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

type windowsProxyBackend struct{}

func proxyConnectionRefused(err error) bool { return errors.Is(err, windows.WSAECONNREFUSED) }

func newProxyBackend() proxyBackend          { return windowsProxyBackend{} }
func replaceLeaseFile(from, to string) error { return store.ReplaceFile(from, to) }

var wininet = windows.NewLazySystemDLL("wininet.dll")
var internetQuery = wininet.NewProc("InternetQueryOptionW")
var internetSet = wininet.NewProc("InternetSetOptionW")
var globalFree = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")

type perConnectionOption struct {
	Option uint32
	_      uint32
	Value  uintptr
}
type perConnectionList struct {
	Size       uint32
	_          uint32
	Connection *uint16
	Count      uint32
	Error      uint32
	Options    *perConnectionOption
}

func nativeProxyRead() (flags uint32, server, bypass, pac string, err error) {
	opts := []perConnectionOption{{Option: 1}, {Option: 2}, {Option: 3}, {Option: 4}}
	list := perConnectionList{Count: uint32(len(opts)), Options: &opts[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	size := list.Size
	r, _, callErr := internetQuery.Call(0, 75, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return 0, "", "", "", fmt.Errorf("读取 Windows 连接代理失败：%w", callErr)
	}
	text := func(option *perConnectionOption) string {
		// INTERNET_PER_CONN_OPTION.Value is a native union. Read its pointer
		// member through the union's address instead of retaining an integer
		// and converting it back to a pointer after the Windows call.
		p := *(**uint16)(unsafe.Pointer(&option.Value))
		if p == nil {
			return ""
		}
		defer globalFree.Call(uintptr(unsafe.Pointer(p)))
		return windows.UTF16PtrToString(p)
	}
	runtime.KeepAlive(opts)
	return uint32(opts[0].Value), text(&opts[1]), text(&opts[2]), text(&opts[3]), nil
}

func nativeProxyWrite(v proxyValues) error {
	s, err := windows.UTF16PtrFromString(v.NativeServer)
	if err != nil {
		return err
	}
	b, err := windows.UTF16PtrFromString(v.NativeBypass)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(v.NativePAC)
	if err != nil {
		return err
	}
	opts := []perConnectionOption{{Option: 1, Value: uintptr(v.Flags)}, {Option: 2, Value: uintptr(unsafe.Pointer(s))}, {Option: 3, Value: uintptr(unsafe.Pointer(b))}, {Option: 4, Value: uintptr(unsafe.Pointer(p))}}
	list := perConnectionList{Count: uint32(len(opts)), Options: &opts[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	r, _, callErr := internetSet.Call(0, 75, uintptr(unsafe.Pointer(&list)), uintptr(list.Size))
	// Value is a native union represented as uintptr. Its UTF-16 inputs must
	// remain reachable until the synchronous native call has consumed them.
	runtime.KeepAlive(s)
	runtime.KeepAlive(b)
	runtime.KeepAlive(p)
	runtime.KeepAlive(opts)
	if r == 0 {
		return fmt.Errorf("写入 Windows 连接代理失败：%w", callErr)
	}
	// Notify WinINet consumers of the changed configuration. No HWND broadcast
	// or blocking SendMessage is needed.
	internetSet.Call(0, 95, 0, 0)
	internetSet.Call(0, 37, 0, 0)
	return nil
}

func (windowsProxyBackend) read() (proxyValues, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE)
	if err != nil {
		return proxyValues{}, err
	}
	defer k.Close()
	v := proxyValues{}
	if x, _, e := k.GetIntegerValue("ProxyEnable"); e == nil {
		y := uint32(x)
		v.Enabled = &y
	} else if !errors.Is(e, registry.ErrNotExist) {
		return v, e
	}
	for _, field := range []struct {
		name   string
		target **string
	}{{"ProxyServer", &v.Server}, {"ProxyOverride", &v.Bypass}, {"AutoConfigURL", &v.PAC}} {
		x, _, e := k.GetStringValue(field.name)
		if e == nil {
			*field.target = &x
		} else if !errors.Is(e, registry.ErrNotExist) {
			return v, e
		}
	}
	v.Flags, v.NativeServer, v.NativeBypass, v.NativePAC, err = nativeProxyRead()
	return v, err
}

func (windowsProxyBackend) write(v proxyValues) error {
	if err := nativeProxyWrite(v); err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if v.Enabled == nil {
		err = k.DeleteValue("ProxyEnable")
		if errors.Is(err, registry.ErrNotExist) {
			err = nil
		}
	} else {
		err = k.SetDWordValue("ProxyEnable", *v.Enabled)
	}
	if err != nil {
		return err
	}
	for _, field := range []struct {
		name  string
		value *string
	}{{"ProxyServer", v.Server}, {"ProxyOverride", v.Bypass}, {"AutoConfigURL", v.PAC}} {
		if field.value == nil {
			err = k.DeleteValue(field.name)
			if errors.Is(err, registry.ErrNotExist) {
				err = nil
			}
		} else {
			err = k.SetStringValue(field.name, *field.value)
		}
		if err != nil {
			return err
		}
	}
	internetSet.Call(0, 39, 0, 0)
	internetSet.Call(0, 37, 0, 0)
	return nil
}

func (windowsProxyBackend) lock() (func(), error) {
	return lockProxyMutex(`Local\Rain-System-Proxy-Lease`)
}

func lockProxyMutex(key string) (func(), error) {
	name, err := windows.UTF16PtrFromString(key)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	// A Windows mutex belongs to the acquiring OS thread. Registry and
	// WinINet calls can otherwise resume on another thread before release.
	runtime.LockOSThread()
	r, err := windows.WaitForSingleObject(h, 3000)
	if err != nil || r != windows.WAIT_OBJECT_0 && r != windows.WAIT_ABANDONED {
		windows.CloseHandle(h)
		runtime.UnlockOSThread()
		return nil, fmt.Errorf("其他程序正在更改 Rain 系统代理，请稍后重试")
	}
	return func() {
		windows.ReleaseMutex(h)
		windows.CloseHandle(h)
		runtime.UnlockOSThread()
	}, nil
}

func processStarted(pid int) (int64, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)
	var creation, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return int64(creation.HighDateTime)<<32 | int64(creation.LowDateTime), nil
}
func currentProcessStarted() (int64, error) { return processStarted(os.Getpid()) }
func (windowsProxyBackend) alive(pid int, started int64) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		// An inaccessible owner is not proof of a crash. A nonexistent PID is
		// ERROR_INVALID_PARAMETER; preserve the lease on other query failures.
		return !errors.Is(err, windows.ERROR_INVALID_PARAMETER)
	}
	defer windows.CloseHandle(h)
	// A terminated process object can remain queryable while another handle
	// exists. Creation time alone does not prove that its lease owner is alive.
	wait, err := windows.WaitForSingleObject(h, 0)
	if err != nil {
		return true
	}
	if wait != uint32(windows.WAIT_TIMEOUT) {
		return false
	}
	var creation, exit, kernel, user windows.Filetime
	if windows.GetProcessTimes(h, &creation, &exit, &kernel, &user) != nil {
		return true
	}
	return int64(creation.HighDateTime)<<32|int64(creation.LowDateTime) == started
}

func Elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }
