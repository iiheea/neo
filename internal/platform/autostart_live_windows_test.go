//go:build windows

package platform

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const liveRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`

type liveRunValue struct {
	Exists bool
	Kind   uint32
	Data   []byte
}

func readLiveRunValue(k registry.Key, name string) (liveRunValue, error) {
	data := make([]byte, 64<<10)
	size, kind, err := k.GetValue(name, data)
	if errors.Is(err, registry.ErrNotExist) {
		return liveRunValue{}, nil
	}
	if err != nil {
		return liveRunValue{}, err
	}
	return liveRunValue{Exists: true, Kind: kind, Data: append([]byte(nil), data[:size]...)}, nil
}
func otherLiveRunValues(k registry.Key) (map[string]liveRunValue, error) {
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return nil, err
	}
	values := map[string]liveRunValue{}
	for _, name := range names {
		if name == "Rain" {
			continue
		}
		value, e := readLiveRunValue(k, name)
		if e != nil {
			return nil, e
		}
		values[name] = value
	}
	return values, nil
}
func restoreLiveRunValue(k registry.Key, v liveRunValue) error {
	if !v.Exists {
		err := k.DeleteValue("Rain")
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return err
	}
	name, _ := windows.UTF16PtrFromString("Rain")
	var ptr uintptr
	if len(v.Data) > 0 {
		ptr = uintptr(unsafe.Pointer(&v.Data[0]))
	}
	code, _, _ := windows.NewLazySystemDLL("advapi32.dll").NewProc("RegSetValueExW").Call(uintptr(k), uintptr(unsafe.Pointer(name)), 0, uintptr(v.Kind), ptr, uintptr(len(v.Data)))
	if code != 0 {
		return fmt.Errorf("restore Run Rain failed with code %d", code)
	}
	return nil
}

func TestLiveWindowsAutostartExactRegistrationAndRestore(t *testing.T) {
	if os.Getenv("RAIN_AUTOSTART_LIVE") != "1" {
		t.Skip("explicit actual Run registration authorization required")
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, liveRunKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	original, err := readLiveRunValue(k, "Rain")
	if err != nil {
		t.Fatal(err)
	}
	others, err := otherLiveRunValues(k)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := restoreLiveRunValue(k, original); err != nil {
			t.Error(err)
			return
		}
		restored, err := readLiveRunValue(k, "Rain")
		if err != nil || !reflect.DeepEqual(original, restored) {
			t.Error("Run Rain exact restoration failed", err)
		}
		after, err := otherLiveRunValues(k)
		if err != nil || !reflect.DeepEqual(others, after) {
			t.Error("unrelated Run values changed", err)
		}
	}()
	dir := filepath.Join(t.TempDir(), "installed Rain")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	source, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "Rain.exe")
	data, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(exe, data, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestLiveAutostartRegistrationHelper$", "-test.v")
	cmd.Env = append(os.Environ(), "RAIN_AUTOSTART_HELPER=1")
	HideCommand(cmd)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("registration helper failed: %v %s", err, output)
	}
	value, err := readLiveRunValue(k, "Rain")
	if err != nil {
		t.Fatal(err)
	}
	registered, kind, err := k.GetStringValue("Rain")
	if err != nil {
		t.Fatal(err)
	}
	if !value.Exists || kind != registry.SZ || registered != fmt.Sprintf("\"%s\" --tray", exe) {
		t.Fatal("Run registration did not contain exact quoted absolute Rain.exe path and --tray")
	}
	if !filepath.IsAbs(exe) || filepath.Base(exe) != "Rain.exe" {
		t.Fatal("helper executable path invalid")
	}
	if err = SetAutoStart(false); err != nil {
		t.Fatal(err)
	}
	removed, err := readLiveRunValue(k, "Rain")
	if err != nil || removed.Exists {
		t.Fatal("disable did not remove only Rain", err)
	}
	after, err := otherLiveRunValues(k)
	if err != nil || !reflect.DeepEqual(others, after) {
		t.Fatal("disable changed unrelated Run values", err)
	}
	if err = SetAutoStart(false); err != nil {
		t.Fatal("repeat disable not idempotent", err)
	}
	// Restore and verify before declaring a pass, in addition to deferred cleanup.
	if err = restoreLiveRunValue(k, original); err != nil {
		t.Fatal(err)
	}
	restored, err := readLiveRunValue(k, "Rain")
	if err != nil || original.Exists != restored.Exists || original.Kind != restored.Kind || !bytes.Equal(original.Data, restored.Data) {
		t.Fatal("original value/type not restored", err)
	}
	t.Logf("production registration/disable passed; original Rain existence=%t type=%d restored exactly; unrelated Run items unchanged", original.Exists, original.Kind)
}
func TestLiveAutostartRegistrationHelper(t *testing.T) {
	if os.Getenv("RAIN_AUTOSTART_HELPER") != "1" {
		t.Skip("subprocess only")
	}
	if err := SetAutoStart(true); err != nil {
		t.Fatal(err)
	}
}
