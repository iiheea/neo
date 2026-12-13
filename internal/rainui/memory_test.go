package rainui

import (
	"rain/internal/client"
	"rain/internal/platform"
	"testing"
	"time"
)

func TestMemorySamplingFollowsActualConsumers(t *testing.T) {
	for page := range 5 {
		for _, modal := range []string{"", "ports", "kernel"} {
			g := &Game{page: page, view: client.View{Modal: modal}}
			if g.needsMemorySample(true) {
				t.Fatal("suspended UI requested sampling")
			}
			if got, want := g.needsMemorySample(false), page == 0 || modal == "kernel"; got != want {
				t.Fatalf("page=%d modal=%s: got %v want %v", page, modal, got, want)
			}
		}
	}
}

func TestMemoryPresentationOnlyUsesCompleteRealValues(t *testing.T) {
	s := platform.MemorySample{Host: platform.MemoryValue{Bytes: 64 << 20, Known: true}}
	p := presentMemory(s)
	if p.total != "64.0 MB" || p.host != "64.0 MB" || p.kernel != "未运行" {
		t.Fatalf("idle: %+v", p)
	}
	s.KernelProcesses = 1
	p = presentMemory(s)
	if p.complete || p.total != "未获取" || p.kernel != "未获取" {
		t.Fatalf("unknown core became zero: %+v", p)
	}
	s.Kernel = platform.MemoryValue{Bytes: 20 << 20, Known: true}
	p = presentMemory(s)
	if p.total != "84.0 MB" || p.kernel != "20.0 MB" || !p.complete {
		t.Fatalf("total: %+v", p)
	}
	s.Host = platform.MemoryValue{}
	if presentMemory(s).total != "未获取" {
		t.Fatal("partial sum presented as total")
	}
	if memoryText(platform.MemoryValue{Known: true}) != "0.0 MB" || memoryText(platform.MemoryValue{}) != "未获取" {
		t.Fatal("real zero and missing conflated")
	}
}

func TestMemoryRefreshOnlyChangesVisibleValues(t *testing.T) {
	a := client.View{Memory: platform.MemorySample{Host: platform.MemoryValue{Bytes: 64 << 20, Known: true}}}
	b := a
	b.Memory.SampledAt = time.Now()
	b.Memory.Host.Bytes += 100
	if viewChangedOnPage(a, b, 0) {
		t.Fatal("timestamp/subdecimal bytes rebuilt overview")
	}
	b.Memory.Host.Bytes += 1 << 20
	if !viewChangedOnPage(a, b, 0) {
		t.Fatal("new displayed memory missed")
	}
	for _, page := range []int{1, 2, 3, 4} {
		if viewChangedOnPage(a, b, page) {
			t.Fatalf("memory rebuilt unrelated page %d", page)
		}
	}
	a.Modal, b.Modal = "kernel", "kernel"
	if !viewChangedOnPage(a, b, 4) {
		t.Fatal("open kernel details remained stale")
	}
}
