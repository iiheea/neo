//go:build windows && amd64

package vulkan

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestNativePointerCallKeepsOutputWithoutAllocation(t *testing.T) {
	d := &Device{dll: windows.NewLazySystemDLL("kernel32.dll"), procs: map[string]*windows.LazyProc{}}
	var counter int64
	d.invokePointer("QueryPerformanceCounter", 0, pointer(&counter), 0)
	if counter <= 0 || d.callPointer != nil {
		t.Fatalf("counter=%d, retained pointer=%p", counter, d.callPointer)
	}
	var code uint32
	d.invokePointer("GetExitCodeProcess", 1, pointer(&code), ^uintptr(0), 0)
	if code != 259 || d.callPointer != nil {
		t.Fatalf("current process code=%d, retained pointer=%p", code, d.callPointer)
	}
	if allocs := testing.AllocsPerRun(200, func() {
		d.invokePointer("GetExitCodeProcess", 1, pointer(&code), ^uintptr(0), 0)
	}); allocs != 0 {
		t.Fatalf("typed pointer call allocated: %v", allocs)
	}
}

func TestNativePointerCallRejectsInvalidArgumentPositions(t *testing.T) {
	for _, index := range []int{-1, 1} {
		t.Run(string(rune('0'+index+1)), func(t *testing.T) {
			d := &Device{}
			defer func() {
				if recover() == nil || d.callPointer != nil {
					t.Fatal("invalid call did not reject the slot before retaining a pointer")
				}
			}()
			d.invokePointer("unused", index, nil, 0)
		})
	}
}

func BenchmarkNativePointerCalls(b *testing.B) {
	d := &Device{dll: windows.NewLazySystemDLL("kernel32.dll"), procs: map[string]*windows.LazyProc{}, device: ^uintptr(0)}
	var code uint32
	d.invokePointer("GetExitCodeProcess", 1, pointer(&code), d.device, 0)
	b.Run("interface", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d.invoke("GetExitCodeProcess", d.device, pointer(&code))
		}
	})
	b.Run("typed-pointer", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			d.invokePointer("GetExitCodeProcess", 1, pointer(&code), d.device, 0)
		}
	})
}
