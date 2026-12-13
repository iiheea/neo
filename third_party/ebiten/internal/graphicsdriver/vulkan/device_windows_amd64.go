//go:build windows && amd64

// Package vulkan implements the native Windows Vulkan foundation without CGO.
// It loads the system Vulkan loader directly; it does not use OpenGL, ANGLE,
// WebGPU or a software renderer. Window presentation is added separately.
package vulkan

import (
	"encoding/binary"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type header struct {
	SType uint32
	Next  unsafe.Pointer
}
type applicationInfo struct {
	header
	Name                      unsafe.Pointer
	Version                   uint32
	Engine                    unsafe.Pointer
	EngineVersion, APIVersion uint32
}
type instanceInfo struct {
	header
	Flags          uint32
	Application    unsafe.Pointer
	LayerCount     uint32
	Layers         unsafe.Pointer
	ExtensionCount uint32
	Extensions     unsafe.Pointer
}
type queueInfo struct {
	header
	Flags, Family, Count uint32
	Priorities           unsafe.Pointer
}
type deviceInfo struct {
	header
	Flags, QueueCount    uint32
	Queues               unsafe.Pointer
	LayerCount           uint32
	Layers               unsafe.Pointer
	ExtensionCount       uint32
	Extensions, Features unsafe.Pointer
}
type queueProperties struct {
	Flags, Count, TimestampBits uint32
	Granularity                 [3]uint32
}
type memoryType struct{ Flags, Heap uint32 }
type memoryHeap struct {
	Size  uint64
	Flags uint32
}
type memoryProperties struct {
	TypeCount uint32
	Types     [32]memoryType
	HeapCount uint32
	Heaps     [16]memoryHeap
}
type memoryRequirements struct {
	Size, Alignment uint64
	TypeBits        uint32
}
type allocateInfo struct {
	header
	Size uint64
	Type uint32
}
type imageInfo struct {
	header
	Flags, Type, Format                                                  uint32
	Extent                                                               [3]uint32
	MipLevels, ArrayLayers, Samples, Tiling, Usage, Sharing, FamilyCount uint32
	Families                                                             unsafe.Pointer
	InitialLayout                                                        uint32
}
type bufferInfo struct {
	header
	Flags                       uint32
	Size                        uint64
	Usage, Sharing, FamilyCount uint32
	Families                    unsafe.Pointer
}
type commandPoolInfo struct {
	header
	Flags, Family uint32
}
type commandAllocateInfo struct {
	header
	Pool         uint64
	Level, Count uint32
}
type commandBeginInfo struct {
	header
	Flags       uint32
	Inheritance unsafe.Pointer
}
type fenceInfo struct {
	header
	Flags uint32
}
type submitInfo struct {
	header
	WaitCount                  uint32
	WaitSemaphores, WaitStages unsafe.Pointer
	CommandCount               uint32
	Commands                   unsafe.Pointer
	SignalCount                uint32
	SignalSemaphores           unsafe.Pointer
}
type imageRange struct{ Aspect, BaseMip, Levels, BaseLayer, Layers uint32 }
type imageBarrier struct {
	header
	SourceAccess, DestinationAccess, OldLayout, NewLayout, SourceFamily, DestinationFamily uint32
	Image                                                                                  uint64
	Range                                                                                  imageRange
}
type bufferBarrier struct {
	header
	SourceAccess, DestinationAccess, SourceFamily, DestinationFamily uint32
	Buffer, Offset, Size                                             uint64
}
type imageCopy struct {
	Offset                 uint64
	RowLength, ImageHeight uint32
	Subresource            [4]uint32
	ImageOffset            [3]int32
	Extent                 [3]uint32
}

// Info is obtained from actual vkEnumeratePhysicalDevices/property calls.
type Info struct {
	Backend             string `json:"backend"`
	Device              string `json:"device"`
	APIVersion          string `json:"api_version"`
	DriverVersion       uint32 `json:"driver_version_raw"`
	VendorID            uint32 `json:"vendor_id"`
	DeviceID            uint32 `json:"device_id"`
	DeviceType          uint32 `json:"device_type"`
	QueueFamily         uint32 `json:"graphics_queue_family"`
	MaxImageDimension2D uint32 `json:"max_image_dimension_2d"`
	CGO                 bool   `json:"cgo"`
}

type Device struct {
	mu                                sync.Mutex
	dll                               *windows.LazyDLL
	procs                             map[string]*windows.LazyProc
	instance, physical, device, queue uintptr
	pool                              uint64
	memory                            memoryProperties
	info                              Info
	callArgs                          [16]uintptr
	callPointer                       unsafe.Pointer
	callTiming                        *nativeCallTiming
}

func pointer[T any](v *T) unsafe.Pointer { return unsafe.Pointer(v) }
func (d *Device) proc(name string) *windows.LazyProc {
	if p := d.procs[name]; p != nil {
		return p
	}
	p := d.dll.NewProc(name)
	d.procs[name] = p
	return p
}
func nativeArgs(values []uintptr, args []any) {
	for i, arg := range args {
		switch v := arg.(type) {
		case uintptr:
			values[i] = v
		case unsafe.Pointer:
			values[i] = uintptr(v)
		case int:
			values[i] = uintptr(v)
		case uint32:
			values[i] = uintptr(v)
		case uint64:
			values[i] = uintptr(v)
		default:
			panic(fmt.Sprintf("unsupported Vulkan argument %T", arg))
		}
	}
}
func (d *Device) invoke(name string, args ...any) {
	if d.callTiming != nil {
		defer d.callTiming.finish(name, time.Now())
	}
	// Device calls are serialized by the render thread (and the isolated
	// device helpers' mutex). LazyProc.Call makes local argument arrays escape,
	// so retain one conversion buffer per device instead of allocating per call.
	nativeArgs(d.callArgs[:], args)
	d.proc(name).Call(d.callArgs[:len(args)]...)
	runtime.KeepAlive(args)
}

// invokeValues is only for Vulkan handles, offsets and integer values, never
// converted Go pointers. Pointer-bearing calls use invoke or invokePointer so
// their references remain live. Copying scalars into the same
// device-owned call buffer avoids both interface boxing and a per-call array.
func (d *Device) invokeValues(name string, args ...uintptr) {
	if d.callTiming != nil {
		defer d.callTiming.finish(name, time.Now())
	}
	copy(d.callArgs[:], args)
	d.proc(name).Call(d.callArgs[:len(args)]...)
}

// invokePointer handles serialized native calls with one pointer argument.
// Keep the pointer in a GC-visible device field for the whole synchronous call;
// callers supply actual unsafe.Pointer values, never converted Go addresses in
// args. Reusing the existing scalar buffer avoids boxing handles and offsets.
func (d *Device) invokePointer(name string, index int, value unsafe.Pointer, args ...uintptr) {
	if d.callTiming != nil {
		defer d.callTiming.finish(name, time.Now())
	}
	if len(args) > len(d.callArgs) || index < 0 || index >= len(args) {
		panic("invalid Vulkan pointer argument position")
	}
	d.callPointer = value
	defer func() { d.callPointer = nil }()
	copy(d.callArgs[:], args)
	d.callArgs[index] = uintptr(value)
	d.proc(name).Call(d.callArgs[:len(args)]...)
	runtime.KeepAlive(value)
}

func (d *Device) result(name string, args ...any) error {
	if d.callTiming != nil {
		defer d.callTiming.finish(name, time.Now())
	}
	p := d.proc(name)
	if err := p.Find(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	nativeArgs(d.callArgs[:], args)
	r, _, _ := p.Call(d.callArgs[:len(args)]...)
	runtime.KeepAlive(args)
	if int32(r) != 0 {
		return fmt.Errorf("%s: VkResult %d", name, int32(r))
	}
	return nil
}
func version(v uint32) string { return fmt.Sprintf("%d.%d.%d", (v>>22)&127, (v>>12)&1023, v&4095) }

func Open() (*Device, error) { return open(false) }
func open(surfaceExtensions bool, shared ...bool) (_ *Device, err error) {
	d := &Device{dll: windows.NewLazySystemDLL("vulkan-1.dll"), procs: map[string]*windows.LazyProc{}}
	if err = d.dll.Load(); err != nil {
		return nil, fmt.Errorf("Vulkan loader: %w", err)
	}
	defer func() {
		if err != nil {
			d.Close()
		}
	}()
	name, _ := windows.BytePtrFromString("Rain Go Vulkan")
	app := applicationInfo{header: header{SType: 0}, Name: pointer(name), Version: 1, Engine: pointer(name), EngineVersion: 1, APIVersion: (1 << 22) | (1 << 12)}
	create := instanceInfo{header: header{SType: 1}, Application: pointer(&app)}
	var extensions []*byte
	if surfaceExtensions {
		for _, extension := range []string{"VK_KHR_surface", "VK_KHR_win32_surface"} {
			name, _ := windows.BytePtrFromString(extension)
			extensions = append(extensions, name)
		}
		create.ExtensionCount = uint32(len(extensions))
		create.Extensions = pointer(&extensions[0])
	}
	if err = d.result("vkCreateInstance", pointer(&create), 0, pointer(&d.instance)); err != nil {
		return nil, err
	}
	runtime.KeepAlive(name)
	runtime.KeepAlive(extensions)
	var count uint32
	if err = d.result("vkEnumeratePhysicalDevices", d.instance, pointer(&count), 0); err != nil {
		return nil, err
	}
	if count == 0 || count > 64 {
		return nil, fmt.Errorf("Vulkan physical device count %d", count)
	}
	physical := make([]uintptr, count)
	if err = d.result("vkEnumeratePhysicalDevices", d.instance, pointer(&count), pointer(&physical[0])); err != nil {
		return nil, err
	}
	var selected [1024]uint64
	score := -1
	for _, p := range physical[:count] {
		var properties [1024]uint64
		d.invoke("vkGetPhysicalDeviceProperties", p, pointer(&properties[0]))
		raw := unsafe.Slice((*byte)(unsafe.Pointer(&properties[0])), len(properties)*8)
		kind := binary.LittleEndian.Uint32(raw[16:20])
		candidate := 0
		if kind == 2 {
			candidate = 2
		} else if kind == 1 {
			candidate = 1
		}
		if candidate > score {
			score = candidate
			d.physical = p
			selected = properties
		}
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&selected[0])), len(selected)*8)
	d.info = Info{Backend: "Vulkan", Device: strings.TrimRight(string(raw[20:276]), "\x00"), APIVersion: version(binary.LittleEndian.Uint32(raw[:4])), DriverVersion: binary.LittleEndian.Uint32(raw[4:8]), VendorID: binary.LittleEndian.Uint32(raw[8:12]), DeviceID: binary.LittleEndian.Uint32(raw[12:16]), DeviceType: binary.LittleEndian.Uint32(raw[16:20]), MaxImageDimension2D: binary.LittleEndian.Uint32(raw[300:304])}
	var queues uint32
	d.invoke("vkGetPhysicalDeviceQueueFamilyProperties", d.physical, pointer(&queues), 0)
	if queues == 0 || queues > 128 {
		return nil, fmt.Errorf("Vulkan queue family count %d", queues)
	}
	properties := make([]queueProperties, queues)
	d.invoke("vkGetPhysicalDeviceQueueFamilyProperties", d.physical, pointer(&queues), pointer(&properties[0]))
	found := false
	for i, q := range properties[:queues] {
		if q.Count > 0 && q.Flags&1 != 0 {
			d.info.QueueFamily = uint32(i)
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("Vulkan device has no graphics queue")
	}
	priority := float32(1)
	q := queueInfo{header: header{SType: 2}, Family: d.info.QueueFamily, Count: 1, Priorities: pointer(&priority)}
	dc := deviceInfo{header: header{SType: 3}, QueueCount: 1, Queues: pointer(&q)}
	var deviceExtensions [2]*byte
	if len(shared) > 0 && shared[0] {
		deviceExtensions[0], _ = windows.BytePtrFromString("VK_KHR_external_memory_win32")
		deviceExtensions[1], _ = windows.BytePtrFromString("VK_KHR_win32_keyed_mutex")
		dc.ExtensionCount = 2
		dc.Extensions = pointer(&deviceExtensions[0])
	}
	if err = d.result("vkCreateDevice", d.physical, pointer(&dc), 0, pointer(&d.device)); err != nil {
		return nil, err
	}
	runtime.KeepAlive(deviceExtensions)
	runtime.KeepAlive(q)
	runtime.KeepAlive(priority)
	d.invoke("vkGetDeviceQueue", d.device, uintptr(d.info.QueueFamily), 0, pointer(&d.queue))
	d.invoke("vkGetPhysicalDeviceMemoryProperties", d.physical, pointer(&d.memory))
	pc := commandPoolInfo{header: header{SType: 39}, Flags: 2, Family: d.info.QueueFamily}
	if err = d.result("vkCreateCommandPool", d.device, pointer(&pc), 0, pointer(&d.pool)); err != nil {
		return nil, err
	}
	return d, nil
}
func (d *Device) Info() Info { return d.info }
func (d *Device) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.device != 0 {
		d.invoke("vkDeviceWaitIdle", d.device)
		if d.pool != 0 {
			d.invoke("vkDestroyCommandPool", d.device, uintptr(d.pool), 0)
			d.pool = 0
		}
		d.invoke("vkDestroyDevice", d.device, 0)
		d.device = 0
	}
	if d.instance != 0 {
		d.invoke("vkDestroyInstance", d.instance, 0)
		d.instance = 0
	}
}
func (d *Device) memoryType(bits, required uint32) (uint32, error) {
	for i := uint32(0); i < d.memory.TypeCount; i++ {
		if bits&(1<<i) != 0 && d.memory.Types[i].Flags&required == required {
			return i, nil
		}
	}
	return 0, fmt.Errorf("Vulkan no memory type matching bits=%#x flags=%#x", bits, required)
}
func (d *Device) allocate(requirements memoryRequirements, flags uint32) (uint64, error) {
	t, err := d.memoryType(requirements.TypeBits, flags)
	if err != nil {
		return 0, err
	}
	info := allocateInfo{header: header{SType: 5}, Size: requirements.Size, Type: t}
	var memory uint64
	if err = d.result("vkAllocateMemory", d.device, pointer(&info), 0, pointer(&memory)); err != nil {
		return 0, err
	}
	return memory, nil
}

// ClearRGBA submits a real optimal-tiled Vulkan image clear, transfers it to a
// host-coherent buffer and waits on a fence before reading. No window is made.
func (d *Device) ClearRGBA(width, height int, rgba [4]float32) ([]byte, error) {
	return d.renderRGBA(width, height, rgba, nil, nil, nil)
}
func (d *Device) renderRGBA(width, height int, rgba [4]float32, vertex, fragment []byte, draw *DrawData) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.device == 0 {
		return nil, fmt.Errorf("Vulkan device is closed")
	}
	if width <= 0 || height <= 0 || width > int(d.info.MaxImageDimension2D) || height > int(d.info.MaxImageDimension2D) || uint64(width)*uint64(height) > 16_777_216 {
		return nil, fmt.Errorf("invalid Vulkan image dimensions %dx%d", width, height)
	}
	size := uint64(width) * uint64(height) * 4
	create := imageInfo{header: header{SType: 14}, Type: 1, Format: 37, Extent: [3]uint32{uint32(width), uint32(height), 1}, MipLevels: 1, ArrayLayers: 1, Samples: 1, Usage: 0x17}
	var img uint64
	if err := d.result("vkCreateImage", d.device, pointer(&create), 0, pointer(&img)); err != nil {
		return nil, err
	}
	var requirements memoryRequirements
	d.invoke("vkGetImageMemoryRequirements", d.device, uintptr(img), pointer(&requirements))
	memory, err := d.allocate(requirements, 1)
	if err != nil {
		d.invoke("vkDestroyImage", d.device, uintptr(img), 0)
		return nil, err
	}
	defer func() {
		d.invoke("vkDestroyImage", d.device, uintptr(img), 0)
		d.invoke("vkFreeMemory", d.device, uintptr(memory), 0)
	}()
	if err = d.result("vkBindImageMemory", d.device, uintptr(img), uintptr(memory), 0); err != nil {
		return nil, err
	}
	bc := bufferInfo{header: header{SType: 12}, Size: size, Usage: 2}
	var buffer uint64
	if err = d.result("vkCreateBuffer", d.device, pointer(&bc), 0, pointer(&buffer)); err != nil {
		return nil, err
	}
	d.invoke("vkGetBufferMemoryRequirements", d.device, uintptr(buffer), pointer(&requirements))
	bufferMemory, err := d.allocate(requirements, 6)
	if err != nil {
		d.invoke("vkDestroyBuffer", d.device, uintptr(buffer), 0)
		return nil, err
	}
	defer func() {
		d.invoke("vkDestroyBuffer", d.device, uintptr(buffer), 0)
		d.invoke("vkFreeMemory", d.device, uintptr(bufferMemory), 0)
	}()
	if err = d.result("vkBindBufferMemory", d.device, uintptr(buffer), uintptr(bufferMemory), 0); err != nil {
		return nil, err
	}
	var triangle *trianglePass
	if len(vertex) != 0 || len(fragment) != 0 {
		triangle, err = d.newTrianglePass(img, width, height, vertex, fragment, draw)
		if err != nil {
			return nil, err
		}
		defer triangle.close()
	}
	var command uintptr
	alloc := commandAllocateInfo{header: header{SType: 40}, Pool: d.pool, Count: 1}
	if err = d.result("vkAllocateCommandBuffers", d.device, pointer(&alloc), pointer(&command)); err != nil {
		return nil, err
	}
	defer d.invoke("vkFreeCommandBuffers", d.device, uintptr(d.pool), 1, pointer(&command))
	begin := commandBeginInfo{header: header{SType: 42}, Flags: 1}
	if err = d.result("vkBeginCommandBuffer", command, pointer(&begin)); err != nil {
		return nil, err
	}
	subresource := imageRange{Aspect: 1, Levels: 1, Layers: 1}
	writeStage, writeAccess, writeLayout := uint32(0x1000), uint32(0x1000), uint32(7)
	if triangle != nil {
		writeStage, writeAccess, writeLayout = 0x400, 0x100, 2
	}
	barrier := imageBarrier{header: header{SType: 45}, DestinationAccess: writeAccess, NewLayout: writeLayout, SourceFamily: ^uint32(0), DestinationFamily: ^uint32(0), Image: img, Range: subresource}
	d.invoke("vkCmdPipelineBarrier", command, 1, writeStage, 0, 0, 0, 0, 0, 1, pointer(&barrier))
	if triangle != nil {
		triangle.draw(command, width, height, rgba)
	} else {
		d.invoke("vkCmdClearColorImage", command, uintptr(img), 7, pointer(&rgba[0]), 1, pointer(&subresource))
	}
	barrier.SourceAccess, barrier.DestinationAccess, barrier.OldLayout, barrier.NewLayout = writeAccess, 0x800, writeLayout, 6
	d.invoke("vkCmdPipelineBarrier", command, writeStage, 0x1000, 0, 0, 0, 0, 0, 1, pointer(&barrier))
	copyRegion := imageCopy{Subresource: [4]uint32{1, 0, 0, 1}, Extent: [3]uint32{uint32(width), uint32(height), 1}}
	d.invoke("vkCmdCopyImageToBuffer", command, uintptr(img), 6, uintptr(buffer), 1, pointer(&copyRegion))
	host := bufferBarrier{header: header{SType: 44}, SourceAccess: 0x1000, DestinationAccess: 0x2000, SourceFamily: ^uint32(0), DestinationFamily: ^uint32(0), Buffer: buffer, Size: size}
	d.invoke("vkCmdPipelineBarrier", command, 0x1000, 0x4000, 0, 0, 0, 1, pointer(&host), 0, 0)
	if err = d.result("vkEndCommandBuffer", command); err != nil {
		return nil, err
	}
	fc := fenceInfo{header: header{SType: 8}}
	var fence uint64
	if err = d.result("vkCreateFence", d.device, pointer(&fc), 0, pointer(&fence)); err != nil {
		return nil, err
	}
	defer d.invoke("vkDestroyFence", d.device, uintptr(fence), 0)
	submit := submitInfo{header: header{SType: 4}, CommandCount: 1, Commands: pointer(&command)}
	if err = d.result("vkQueueSubmit", d.queue, 1, pointer(&submit), uintptr(fence)); err != nil {
		return nil, err
	}
	if err = d.result("vkWaitForFences", d.device, 1, pointer(&fence), 1, ^uintptr(0)); err != nil {
		d.invoke("vkDeviceWaitIdle", d.device)
		return nil, err
	}
	var mapped unsafe.Pointer
	if err = d.result("vkMapMemory", d.device, uintptr(bufferMemory), 0, uintptr(size), 0, pointer(&mapped)); err != nil {
		return nil, err
	}
	pixels := make([]byte, size)
	copy(pixels, unsafe.Slice((*byte)(mapped), int(size)))
	d.invoke("vkUnmapMemory", d.device, uintptr(bufferMemory))
	runtime.KeepAlive(rgba)
	runtime.KeepAlive(barrier)
	runtime.KeepAlive(submit)
	return pixels, nil
}
