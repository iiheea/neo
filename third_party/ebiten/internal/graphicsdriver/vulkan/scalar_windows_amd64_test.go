//go:build windows && amd64

package vulkan

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestScalarNativeCallDoesNotAllocate(t *testing.T) {
	d := &Device{dll: windows.NewLazySystemDLL("kernel32.dll"), procs: map[string]*windows.LazyProc{}, device: ^uintptr(0)}
	// Current-process pseudo-handle: this is a read-only Win32 call and never a
	// Go pointer. Priming the procedure excludes DLL lookup/initialization.
	d.invokeValues("GetProcessId", d.device)
	if allocs := testing.AllocsPerRun(200, func() { d.invokeValues("GetProcessId", d.device) }); allocs != 0 {
		t.Fatalf("scalar native call allocated: %v", allocs)
	}
}

func BenchmarkScalarNativeCalls(b *testing.B) {
	d := &Device{dll: windows.NewLazySystemDLL("kernel32.dll"), procs: map[string]*windows.LazyProc{}, device: ^uintptr(0)}
	d.invokeValues("GetProcessId", d.device)
	b.Run("interface", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d.invoke("GetProcessId", d.device)
		}
	})
	b.Run("scalar", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d.invokeValues("GetProcessId", d.device)
		}
	})
}
