//go:build windows

package platform

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

func HideCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

// Short-lived rule compilers and config checks belong to the same process
// budget and crash cleanup policy as the running core.
type diagnosticOutput []byte

func (b *diagnosticOutput) Write(p []byte) (int, error) {
	const maxBytes = 64 << 10
	*b = append(*b, p[:min(len(p), maxBytes-len(*b))]...)
	return len(p), nil
}

// The job owns descendants; WaitDelay bounds pipes inherited by a helper.
func OwnedCombinedOutput(cmd *exec.Cmd) ([]byte, error) {
	var output diagnosticOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	release, err := OwnProcess(cmd.Process.Pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return output, errors.New("无法隔离维护进程，已停止执行")
	}
	defer release()
	err = cmd.Wait()
	return output, err
}

// A kill-on-close Job Object also cleans the owned core up if the UI crashes.
func OwnProcess(pid int) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	err = windows.AssignProcessToJobObject(job, proc)
	windows.CloseHandle(proc)
	if err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	forget := trackOwnedProcess(pid)
	return func() { forget(); windows.CloseHandle(job) }, nil
}

func Lock(dir string) (func(), error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	name, _ := windows.UTF16PtrFromString(fmt.Sprintf("Local\\Rain-%x", sha256.Sum256([]byte(strings.ToLower(filepath.Clean(dir))))))
	h, err := windows.CreateMutex(nil, false, name)
	if err == windows.ERROR_ALREADY_EXISTS {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return nil, fmt.Errorf("这个 Rain 数据目录已有程序在运行")
	}
	if err != nil {
		return nil, err
	}
	return func() { windows.CloseHandle(h) }, nil
}

func Alert(message string) {
	t, _ := windows.UTF16PtrFromString("Rain")
	m, _ := windows.UTF16PtrFromString(message)
	windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), 0x10)
}

type Usage struct {
	WorkingSet        uint64  `json:"working_set_bytes"`
	PrivateWorkingSet uint64  `json:"private_working_set_bytes,omitempty"`
	PrivateCommit     uint64  `json:"private_commit_bytes"`
	CPUSeconds        float64 `json:"cpu_seconds"`
	MemoryKnown       bool    `json:"memory_known"`
	PrivateKnown      bool    `json:"private_working_set_known"`
}

// UsageNow is a diagnostic sample only; it is never polled by the normal UI.
func UsageNow() Usage {
	reader := processMemoryReader{}
	c, memoryOK, private := reader.read(windows.CurrentProcess())
	var creation, exit, kernel, user windows.Filetime
	windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &kernel, &user)
	ticks := uint64(kernel.HighDateTime)<<32 | uint64(kernel.LowDateTime)
	ticks += uint64(user.HighDateTime)<<32 | uint64(user.LowDateTime)
	return Usage{WorkingSet: uint64(c.WorkingSet), PrivateWorkingSet: private.Bytes, PrivateCommit: uint64(c.Private), CPUSeconds: float64(ticks) / 1e7, MemoryKnown: memoryOK, PrivateKnown: private.Known}
}

// ChooseKernel uses the operating system's file picker, with no web runtime.
func ChooseKernel(owner uintptr) (string, error) {
	return chooseFile(owner, "选择 Xray 内核", "Xray 内核 (*.exe)\x00*.exe\x00所有文件\x00*.*\x00\x00")
}

func ChooseImage(owner uintptr) (string, error) {
	return chooseFile(owner, "选择壁纸", "图片 (*.png;*.jpg;*.jpeg;*.bmp)\x00*.png;*.jpg;*.jpeg;*.bmp\x00\x00")
}

func ChooseNodeFile(owner uintptr) (string, error) {
	return chooseFile(owner, "导入节点", "节点配置 (*.txt;*.yaml;*.yml;*.json)\x00*.txt;*.yaml;*.yml;*.json\x00所有文件\x00*.*\x00\x00")
}

func chooseFile(owner uintptr, caption, extensions string) (string, error) {
	return fileDialog(owner, caption, extensions, "", false)
}

func SaveFile(owner uintptr, name, extensions string) (string, error) {
	return fileDialog(owner, "导出", extensions, name, true)
}

func fileDialog(owner uintptr, caption, extensions, initial string, save bool) (string, error) {
	type openFileName struct {
		Size                         uint32
		Owner, Instance              uintptr
		Filter, CustomFilter         *uint16
		MaxCustomFilter, FilterIndex uint32
		File                         *uint16
		MaxFile                      uint32
		FileTitle                    *uint16
		MaxFileTitle                 uint32
		InitialDir, Title            *uint16
		Flags                        uint32
		FileOffset, FileExtension    uint16
		DefaultExt                   *uint16
		CustomData                   uintptr
		Hook, TemplateName, Reserved uintptr
		Reserved2, FlagsEx           uint32
	}
	file := make([]uint16, 32768)
	if initial != "" {
		copy(file, utf16.Encode([]rune(initial)))
	}
	filter := utf16.Encode([]rune(extensions))
	title, _ := windows.UTF16PtrFromString(caption)
	o := openFileName{File: &file[0], MaxFile: uint32(len(file)), Owner: owner, Filter: &filter[0], Title: title, Flags: 0x00001000 | 0x00000800 | 0x00000008 | 0x00080000}
	o.Size = uint32(unsafe.Sizeof(o))
	method := "GetOpenFileNameW"
	if save {
		method = "GetSaveFileNameW"
		o.Flags = 0x00000002 | 0x00000800 | 0x00000008 | 0x00080000
	}
	r, _, _ := windows.NewLazySystemDLL("comdlg32.dll").NewProc(method).Call(uintptr(unsafe.Pointer(&o)))
	if r == 0 {
		code, _, _ := windows.NewLazySystemDLL("comdlg32.dll").NewProc("CommDlgExtendedError").Call()
		if code != 0 {
			return "", fmt.Errorf("文件选择失败 (%x)", code)
		}
		return "", nil
	}
	return windows.UTF16ToString(file), nil
}

func ClipboardText() string {
	u := windows.NewLazySystemDLL("user32.dll")
	r, _, _ := u.NewProc("OpenClipboard").Call(0)
	if r == 0 {
		return ""
	}
	defer u.NewProc("CloseClipboard").Call()
	h, _, _ := u.NewProc("GetClipboardData").Call(13)
	if h == 0 {
		return ""
	}
	k := windows.NewLazySystemDLL("kernel32.dll")
	size, _, _ := k.NewProc("GlobalSize").Call(h)
	if size < 2 || size > 8<<20 {
		return ""
	}
	p, _, _ := k.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return ""
	}
	defer k.NewProc("GlobalUnlock").Call(h)
	// Copy while the clipboard allocation is locked. Do not turn the returned
	// integer address into a Go pointer: it is owned by the Windows clipboard.
	buf := make([]uint16, size/2)
	k.NewProc("RtlMoveMemory").Call(uintptr(unsafe.Pointer(&buf[0])), p, uintptr(len(buf)*2))
	return windows.UTF16ToString(buf)
}

// Ownership passes to Windows only after SetClipboardData succeeds.
func CopyText(value string) error {
	u := windows.NewLazySystemDLL("user32.dll")
	k := windows.NewLazySystemDLL("kernel32.dll")
	// EmptyClipboard gives ownership to the HWND passed to OpenClipboard.
	// Passing NULL leaves no owner and makes SetClipboardData fail.
	owner, _, _ := u.NewProc("GetTopWindow").Call(0)
	foundOwner := false
	for attempts := 0; owner != 0 && attempts < 4096; attempts++ {
		var pid uint32
		u.NewProc("GetWindowThreadProcessId").Call(owner, uintptr(unsafe.Pointer(&pid)))
		visible, _, _ := u.NewProc("IsWindowVisible").Call(owner)
		if pid == windows.GetCurrentProcessId() && visible != 0 {
			foundOwner = true
			break
		}
		owner, _, _ = u.NewProc("GetWindow").Call(owner, 2)
	}
	if !foundOwner {
		return fmt.Errorf("找不到可用的剪贴板窗口")
	}
	r, _, _ := u.NewProc("OpenClipboard").Call(owner)
	if r == 0 {
		return fmt.Errorf("剪贴板暂时不可用")
	}
	defer u.NewProc("CloseClipboard").Call()
	text := utf16.Encode([]rune(value + "\x00"))
	h, _, _ := k.NewProc("GlobalAlloc").Call(0x0042, uintptr(len(text)*2))
	if h == 0 {
		return fmt.Errorf("无法分配剪贴板内容")
	}
	owned := true
	defer func() {
		if owned {
			k.NewProc("GlobalFree").Call(h)
		}
	}()
	p, _, _ := k.NewProc("GlobalLock").Call(h)
	if p == 0 {
		return fmt.Errorf("无法写入剪贴板")
	}
	k.NewProc("RtlMoveMemory").Call(p, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)*2))
	k.NewProc("GlobalUnlock").Call(h)
	if ok, _, _ := u.NewProc("EmptyClipboard").Call(); ok == 0 {
		return fmt.Errorf("无法更新剪贴板")
	}
	if ok, _, _ := u.NewProc("SetClipboardData").Call(13, h); ok == 0 {
		return fmt.Errorf("无法复制地址")
	}
	owned = false
	return nil
}
