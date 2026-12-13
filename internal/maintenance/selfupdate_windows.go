//go:build windows

package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

type appUpdatePlan struct {
	Schema                                int    `json:"schema"`
	Parent                                uint32 `json:"parent"`
	Target, BackupRoot, Result, OldSHA256 string
	Stage                                 Stage
	SHA256                                map[string]string
}

type AppUpdateResult struct {
	At       time.Time `json:"at"`
	Success  bool      `json:"success"`
	Message  string    `json:"message"`
	StageDir string    `json:"stageDir"`
}

// StartAppUpdate starts the verified new native binary as a small updater.
// The caller must then close its controller and exit normally; the updater
// waits for that exact process to exit before touching installation files.
func StartAppUpdate(stage Stage, target, backupRoot, dataDir string) error {
	if stage.Kind != "app" {
		return errors.New("软件更新类型无效")
	}
	if err := validateAppStage(stage); err != nil {
		return err
	}
	old, err := os.Executable()
	if err != nil {
		return err
	}
	if !samePath(old, filepath.Join(target, "Rain.exe")) {
		return errors.New("请从 Rain 安装目录启动后再更新软件")
	}
	oldSHA, err := fileSHA256(old)
	if err != nil {
		return err
	}
	p := appUpdatePlan{Schema: 1, Parent: uint32(os.Getpid()), Target: target, BackupRoot: backupRoot, Result: filepath.Join(dataDir, "update-result.json"), OldSHA256: oldSHA, Stage: stage, SHA256: map[string]string{}}
	for _, file := range stage.Files {
		sum, e := fileSHA256(file.Source)
		if e != nil {
			return e
		}
		p.SHA256[file.Relative] = sum
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	plan := filepath.Join(stage.Dir, "update-plan.json")
	if err = os.WriteFile(plan, b, 0600); err != nil {
		return err
	}
	cmd := exec.Command(filepath.Join(stage.Dir, "Rain.exe"), "--apply-update-plan", plan)
	cmd.Dir = stage.Dir
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 | 0x00000008}
	if err = cmd.Start(); err != nil {
		return errors.New("无法启动更新程序，当前版本已保留")
	}
	return cmd.Process.Release()
}

// HandleUpdaterArgs is called before parsing normal UI flags or locking the
// account directory. Its helper mode never opens a window or starts a proxy.
func HandleUpdaterArgs(args []string) bool {
	if len(args) != 2 || args[0] != "--apply-update-plan" {
		return false
	}
	plan, err := readAppPlan(args[1])
	if err != nil {
		return true
	}
	err = applyAppPlan(plan)
	result := AppUpdateResult{At: time.Now(), Success: err == nil, Message: "更新完成", StageDir: plan.Stage.Dir}
	if err != nil {
		result.Message = err.Error()
	}
	if b, e := json.MarshalIndent(result, "", "  "); e == nil {
		_ = os.WriteFile(plan.Result, b, 0600)
	}
	if err == nil {
		cmd := exec.Command(filepath.Join(plan.Target, "Rain.exe"))
		cmd.Dir = plan.Target
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		if cmd.Start() == nil {
			_ = cmd.Process.Release()
		}
	}
	return true
}

// ConsumeAppUpdateResult clears only this account's known extraction folder.
// The updater itself cannot remove its running executable on Windows, so the
// next UI process performs bounded retries after receiving the result.
func ConsumeAppUpdateResult(ctx context.Context, dataDir string) (AppUpdateResult, bool, error) {
	var result AppUpdateResult
	file := filepath.Join(dataDir, "update-result.json")
	f, err := os.Open(file)
	if errors.Is(err, os.ErrNotExist) {
		return result, false, nil
	}
	if err != nil {
		return result, false, err
	}
	info, err := f.Stat()
	if err != nil || info.Size() > 64<<10 {
		f.Close()
		return result, false, errors.New("更新结果超出限制")
	}
	err = json.NewDecoder(f).Decode(&result)
	f.Close()
	if err != nil {
		return result, false, errors.New("更新结果无效")
	}
	root := filepath.Join(dataDir, "maintenance")
	if !samePath(filepath.Dir(result.StageDir), root) || !strings.HasPrefix(filepath.Base(result.StageDir), ".extract-") {
		return result, false, errors.New("更新清理目录无效")
	}
	if err = rejectReparse(root, filepath.Join(result.StageDir, "placeholder")); err != nil {
		return result, false, err
	}
	for attempt := 0; attempt < 20; attempt++ {
		if err = ctx.Err(); err != nil {
			return result, true, err
		}
		if err = os.RemoveAll(result.StageDir); err == nil {
			return result, true, os.Remove(file)
		}
		select {
		case <-ctx.Done():
			return result, true, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return result, true, errors.New("更新临时文件仍在使用，下次启动继续清理")
}

func readAppPlan(file string) (appUpdatePlan, error) {
	var p appUpdatePlan
	b, err := os.ReadFile(file)
	if err != nil || len(b) > 256<<10 {
		return p, errors.New("更新计划读取失败")
	}
	if json.Unmarshal(b, &p) != nil || p.Schema != 1 || p.Parent == 0 || p.Stage.Kind != "app" || !filepath.IsAbs(p.Target) || !filepath.IsAbs(p.BackupRoot) || !filepath.IsAbs(p.Result) || !filepath.IsAbs(p.Stage.Dir) {
		return p, errors.New("更新计划无效")
	}
	self, err := os.Executable()
	if err != nil || !samePath(self, filepath.Join(p.Stage.Dir, "Rain.exe")) || !samePath(file, filepath.Join(p.Stage.Dir, "update-plan.json")) {
		return p, errors.New("更新程序路径与计划不符")
	}
	if len(p.Stage.Files) == 0 || len(p.Stage.Files) > 64 || len(p.SHA256) != len(p.Stage.Files) {
		return p, errors.New("更新计划文件列表无效")
	}
	for _, f := range p.Stage.Files {
		if !safeArchivePath(filepath.ToSlash(f.Relative)) || !samePath(f.Source, filepath.Join(p.Stage.Dir, filepath.FromSlash(f.Relative))) {
			return p, errors.New("更新文件路径无效")
		}
		if err = rejectReparse(p.Stage.Dir, f.Source); err != nil {
			return p, err
		}
	}
	return p, nil
}

func applyAppPlan(p appUpdatePlan) error {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.Parent)
	if err == nil {
		defer windows.CloseHandle(h)
		buf := make([]uint16, 32768)
		size := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) != nil || !samePath(windows.UTF16ToString(buf[:size]), filepath.Join(p.Target, "Rain.exe")) {
			return errors.New("等待的 Rain 进程与安装目录不符")
		}
		status, e := windows.WaitForSingleObject(h, 60000)
		if e != nil || status != windows.WAIT_OBJECT_0 {
			return errors.New("Rain 未在一分钟内正常退出，更新取消")
		}
	} else if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return errors.New("无法等待 Rain 正常退出，更新取消")
	}
	if sum, e := fileSHA256(filepath.Join(p.Target, "Rain.exe")); e != nil || sum != p.OldSHA256 {
		return errors.New("安装目录已被其它操作修改，更新取消")
	}
	for _, f := range p.Stage.Files {
		if sum, e := fileSHA256(f.Source); e != nil || sum != p.SHA256[f.Relative] {
			return errors.New("待安装文件已改变，更新取消")
		}
	}
	if err = validateAppStage(p.Stage); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	return Install(ctx, p.Stage, p.Target, p.BackupRoot, func() error {
		sum, e := fileSHA256(filepath.Join(p.Target, "Rain.exe"))
		if e != nil || sum != p.SHA256["Rain.exe"] {
			return errors.New("软件安装后哈希校验失败")
		}
		return nil
	})
}

func samePath(a, b string) bool {
	aa, e := filepath.Abs(a)
	if e != nil {
		return false
	}
	bb, e := filepath.Abs(b)
	return e == nil && strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb))
}
