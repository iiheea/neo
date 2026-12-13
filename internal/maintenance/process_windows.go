//go:build windows

package maintenance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"rain/internal/platform"
)

func BinaryVersion(ctx context.Context, kind, executable string) (string, error) {
	if _, err := os.Stat(executable); err != nil {
		return "", err
	}
	args := []string{"version"}
	if kind == "mihomo" {
		args = []string{"-v"}
	}
	// A freshly extracted executable can undergo the system's first-run scan.
	// Keep the probe bounded and cancellable without rejecting a valid update
	// merely because its first process start takes longer than a warm launch.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = filepath.Dir(executable)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	output, err := platform.OwnedCombinedOutput(cmd)
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("内核版本读取超时或取消：%w", ctx.Err())
		}
		return "", fmt.Errorf("内核版本读取失败：%w", err)
	}
	text := string(output)
	marker := map[string]string{"xray": "xray", "sing": "sing-box", "mihomo": "mihomo"}[kind]
	if marker == "" || !strings.Contains(strings.ToLower(text), marker) {
		return "", errors.New("内核名称与更新类型不符")
	}
	match := regexp.MustCompile(`(?i)(?:^|[^0-9.])v?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)(?:[^0-9.]|$)`).FindStringSubmatch(text)
	if len(match) < 2 {
		return "", errors.New("无法识别内核版本")
	}
	return match[1], nil
}

func CheckConfig(ctx context.Context, kind, executable string, config []byte) error {
	if len(config) > 16<<20 {
		return errors.New("待检查配置超过大小限制")
	}
	f, err := os.CreateTemp(filepath.Dir(executable), ".preflight-*.json")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err = f.Write(config); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	args := []string{"run", "-test", "-c", name}
	if kind == "sing" {
		args = []string{"check", "-c", name}
	} else if kind != "xray" {
		return errors.New("不支持此配置预检类型")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, args...)
	cmd.Dir = filepath.Dir(executable)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if _, err = platform.OwnedCombinedOutput(cmd); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("当前配置未通过新内核校验，已保留旧内核")
	}
	return nil
}

type installLock struct{ handle windows.Handle }

func (l *installLock) Close() error {
	if l.handle != 0 {
		return windows.CloseHandle(l.handle)
	}
	return nil
}
func lockInstall(dir string) (*installLock, error) {
	p, e := windows.UTF16PtrFromString(filepath.Join(dir, ".rain-update.lock"))
	if e != nil {
		return nil, e
	}
	h, e := windows.CreateFile(p, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_TEMPORARY|windows.FILE_FLAG_DELETE_ON_CLOSE, 0)
	if e != nil {
		return nil, errors.New("安装目录不可写或另一个更新正在进行")
	}
	return &installLock{h}, nil
}
