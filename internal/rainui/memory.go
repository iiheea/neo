package rainui

import (
	"fmt"
	"rain/internal/platform"
)

type memoryPresentation struct {
	total, host, kernel      string
	hostTenths, kernelTenths uint64
	complete                 bool
}

func (g *Game) needsMemorySample(suspended bool) bool {
	return !suspended && (g.page == 0 || g.view.Modal == "kernel")
}

func memoryTenths(v platform.MemoryValue) uint64 {
	return (v.Bytes*10 + (1 << 19)) / (1 << 20)
}

// Keep the source's one-decimal 1024-based MB presentation. Only displayed
// changes invalidate the page; timestamp and sub-decimal byte changes do not.
func memoryText(v platform.MemoryValue) string {
	if !v.Known {
		return "未获取"
	}
	n := memoryTenths(v)
	return fmt.Sprintf("%d.%d MB", n/10, n%10)
}

func presentMemory(s platform.MemorySample) memoryPresentation {
	p := memoryPresentation{total: "未获取", host: memoryText(s.Host), kernel: "未运行"}
	if s.KernelProcesses > 0 {
		p.kernel = memoryText(s.Kernel)
	}
	coreKnown := s.KernelProcesses == 0 || s.Kernel.Known
	if s.Host.Known && coreKnown {
		core := uint64(0)
		if s.KernelProcesses > 0 {
			core = s.Kernel.Bytes
		}
		p.complete = true
		p.total = memoryText(platform.MemoryValue{Bytes: s.Host.Bytes + core, Known: true})
		p.hostTenths = memoryTenths(s.Host)
		p.kernelTenths = memoryTenths(platform.MemoryValue{Bytes: core, Known: true})
	}
	return p
}
