package maintenance

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"rain/internal/store"
)

type File struct{ Source, Relative string }
type Stage struct {
	Dir, Kind, Version string
	Files              []File
}

func Extract(ctx context.Context, update Update, archive, root string) (stage Stage, err error) {
	stage.Kind, stage.Version = update.Kind, update.Version
	stage.Dir, err = os.MkdirTemp(root, ".extract-")
	if err != nil {
		return stage, err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(stage.Dir)
		}
	}()
	r, err := zip.OpenReader(archive)
	if err != nil {
		return stage, errors.New("更新包不是有效 ZIP")
	}
	defer r.Close()
	if len(r.File) > 512 {
		return stage, errors.New("更新包含有过多文件")
	}
	seen := map[string]bool{}
	var total uint64
	for _, entry := range r.File {
		if err = ctx.Err(); err != nil {
			return stage, err
		}
		name := strings.ReplaceAll(entry.Name, "\\", "/")
		if !safeArchivePath(name) || entry.Mode()&os.ModeSymlink != 0 {
			return stage, errors.New("更新包包含不安全路径或链接")
		}
		key := strings.ToLower(name)
		if seen[key] {
			return stage, errors.New("更新包包含重复路径")
		}
		seen[key] = true
		total += entry.UncompressedSize64
		if total > 512<<20 || entry.UncompressedSize64 > 128<<20 {
			return stage, errors.New("更新包解压大小超出限制")
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		rel, keep := stagePath(update.Kind, name)
		if !keep {
			continue
		}
		for _, f := range stage.Files {
			if strings.EqualFold(f.Relative, rel) {
				return stage, errors.New("更新包包含重复的安装文件")
			}
		}
		dest := filepath.Join(stage.Dir, filepath.FromSlash(rel))
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return stage, err
		}
		in, openErr := entry.Open()
		if openErr != nil {
			return stage, errors.New("更新包文件读取失败")
		}
		out, openErr := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr != nil {
			in.Close()
			return stage, openErr
		}
		written, copyErr := io.Copy(out, io.LimitReader(in, int64(entry.UncompressedSize64)+1))
		closeErr := out.Close()
		in.Close()
		if copyErr != nil || closeErr != nil || written != int64(entry.UncompressedSize64) {
			return stage, errors.New("更新包解压校验失败")
		}
		stage.Files = append(stage.Files, File{Source: dest, Relative: rel})
	}
	if update.Kind == "app" {
		if err = validateAppStage(stage); err != nil {
			return stage, err
		}
	} else {
		exe := filepath.Join(stage.Dir, coreName(update.Kind))
		if err = validatePE(exe); err != nil {
			return stage, err
		}
		version, e := BinaryVersion(ctx, update.Kind, exe)
		if e != nil {
			return stage, e
		}
		if compareVersion(version, update.Version) != 0 {
			return stage, errors.New("更新包内核版本与官方发布不符")
		}
	}
	ok = true
	return stage, nil
}

func safeArchivePath(name string) bool {
	if name == "" || strings.ContainsRune(name, 0) || strings.Contains(name, ":") || strings.HasPrefix(name, "/") || strings.Contains(name, "//") {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." || part == "." || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") {
			return false
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			return false
		}
	}
	return path.Clean(name) != "."
}

func coreName(kind string) string {
	switch kind {
	case "xray":
		return "xray.exe"
	case "sing":
		return "sing-box.exe"
	case "mihomo":
		return "mihomo.exe"
	}
	return ""
}

func stagePath(kind, name string) (string, bool) {
	base := strings.ToLower(path.Base(name))
	if kind == "app" {
		if name == "Rain.exe" || name == "Rain.ico" || name == "BUILD.json" {
			return name, true
		}
		if strings.HasPrefix(name, "licenses/") && strings.Count(name, "/") == 1 && strings.HasSuffix(base, ".txt") {
			return name, true
		}
		if strings.HasPrefix(name, "runtime/") && strings.Count(name, "/") == 1 {
			switch base {
			case "xray.exe", "sing-box.exe", "mihomo.exe", "libcronet.dll", "wintun.dll", "geoip.dat", "geosite.dat":
				return "runtime/" + base, true
			}
		}
		return "", false
	}
	if base == coreName(kind) || kind == "mihomo" && strings.HasPrefix(base, "mihomo-") && strings.HasSuffix(base, ".exe") {
		return coreName(kind), true
	}
	if kind == "sing" && (base == "libcronet.dll" || base == "wintun.dll") {
		return base, true
	}
	if kind == "xray" && (base == "geoip.dat" || base == "geosite.dat") {
		return base, true
	}
	return "", false
}

func validatePE(file string) error {
	f, err := pe.Open(file)
	if err != nil {
		return errors.New("更新文件不是有效 Windows 可执行文件")
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return errors.New("更新文件不是 Windows amd64 架构")
	}
	return nil
}

func validateAppStage(stage Stage) error {
	exe := filepath.Join(stage.Dir, "Rain.exe")
	if err := validatePE(exe); err != nil {
		return err
	}
	info, err := buildinfo.ReadFile(exe)
	if err != nil || info.Path != "rain/cmd/rain" || info.Main.Path != "rain" || !strings.HasPrefix(info.GoVersion, "go") {
		return errors.New("更新包不是 Rain-Go 原生程序，已保留当前版本")
	}
	b, err := os.ReadFile(filepath.Join(stage.Dir, "BUILD.json"))
	if err != nil || len(b) > 64<<10 {
		return errors.New("更新包缺少有效 BUILD.json")
	}
	var m struct {
		Name, Version, Toolchain string
		ExecutableSHA256         string `json:"executable_sha256"`
	}
	if json.Unmarshal(b, &m) != nil || m.Name != "Rain" || compareVersion(m.Version, stage.Version) != 0 || !strings.HasPrefix(m.Toolchain, "go version go") {
		return errors.New("更新包构建清单与版本不符")
	}
	sum, err := fileSHA256(exe)
	if err != nil || !strings.EqualFold(sum, m.ExecutableSHA256) {
		return errors.New("更新包主程序与构建清单 SHA-256 不符")
	}
	return nil
}

func fileSHA256(file string) (string, error) {
	f, e := os.Open(file)
	if e != nil {
		return "", e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return "", e
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<20 {
		return "", errors.New("待校验文件超过限制或不是普通文件")
	}
	h := sha256.New()
	if _, e = io.Copy(h, io.LimitReader(f, (128<<20)+1)); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Install commits one verified bundle and rolls every replaced file back on
// failure. A context cancellation before/during commit also rolls back.
func Install(ctx context.Context, stage Stage, target, backupRoot string, verify func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(stage.Files) == 0 || len(stage.Files) > 64 || stage.Kind != "app" && coreName(stage.Kind) == "" {
		return errors.New("安装文件列表无效")
	}
	if err := os.MkdirAll(target, 0700); err != nil {
		return err
	}
	lock, err := lockInstall(target)
	if err != nil {
		return err
	}
	defer lock.Close()
	backupDir := filepath.Join(backupRoot, stage.Kind+"-"+time.Now().Format("20060102-150405.000000000"))
	if err = os.MkdirAll(backupDir, 0700); err != nil {
		return err
	}
	prepared := false
	defer func() {
		if !prepared {
			os.RemoveAll(backupDir)
		}
	}()
	type previous struct {
		dest, backup string
		exists       bool
	}
	old := make([]previous, 0, len(stage.Files))
	seen := map[string]bool{}
	for _, file := range stage.Files {
		key := strings.ToLower(filepath.ToSlash(file.Relative))
		if !safeArchivePath(filepath.ToSlash(file.Relative)) || seen[key] {
			return errors.New("安装文件路径无效")
		}
		seen[key] = true
		dest := filepath.Join(target, filepath.FromSlash(file.Relative))
		if err = rejectReparse(target, dest); err != nil {
			return err
		}
		p := previous{dest: dest, backup: filepath.Join(backupDir, filepath.FromSlash(file.Relative))}
		if info, e := os.Lstat(dest); e == nil {
			if !info.Mode().IsRegular() {
				return errors.New("安装目标不是普通文件")
			}
			p.exists = true
			if err = copyAtomic(dest, p.backup); err != nil {
				return err
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		old = append(old, p)
	}
	prepared = true
	if err = pruneBackups(backupRoot, stage.Kind, 5, backupDir); err != nil {
		return err
	}
	rollback := func(cause error) error {
		var failures []string
		for i := len(old) - 1; i >= 0; i-- {
			p := old[i]
			var e error
			if p.exists {
				e = copyAtomic(p.backup, p.dest)
			} else {
				e = os.Remove(p.dest)
				if errors.Is(e, os.ErrNotExist) {
					e = nil
				}
			}
			if e != nil {
				failures = append(failures, filepath.Base(p.dest))
			}
		}
		if len(failures) > 0 {
			return fmt.Errorf("安装失败且回滚未完成（%s）；备份已保留：%w", strings.Join(failures, "、"), cause)
		}
		return fmt.Errorf("安装失败，已恢复原文件：%w", cause)
	}
	for _, file := range stage.Files {
		if err = ctx.Err(); err != nil {
			return rollback(err)
		}
		if err = copyAtomic(file.Source, filepath.Join(target, filepath.FromSlash(file.Relative))); err != nil {
			return rollback(err)
		}
	}
	if verify != nil {
		if err = verify(); err != nil {
			return rollback(err)
		}
	}
	if err = ctx.Err(); err != nil {
		return rollback(err)
	}
	// Retain at most five backups for this particular bundle after a successful
	// commit, never delete an unrelated or pre-existing arbitrary directory.
	return pruneBackups(backupRoot, stage.Kind, 5, backupDir)
}

func copyAtomic(source, dest string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<20 {
		return errors.New("安装文件超过限制或不是普通文件")
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dest), ".install-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer os.Remove(tmp)
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return store.ReplaceFile(tmp, dest)
}

func rejectReparse(root, dest string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	dest, err = filepath.Abs(dest)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, dest)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("安装路径超出目标目录")
	}
	for p := filepath.Dir(dest); ; p = filepath.Dir(p) {
		if info, e := os.Lstat(p); e == nil && info.Mode()&os.ModeSymlink != 0 {
			return errors.New("安装目录包含符号链接")
		}
		if p == root {
			break
		}
		if p == filepath.Dir(p) {
			return errors.New("安装路径无效")
		}
	}
	return nil
}

func pruneBackups(root, kind string, keep int, preserve string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var names []string
	for _, entry := range entries {
		_, stampError := time.Parse("20060102-150405.000000000", strings.TrimPrefix(entry.Name(), kind+"-"))
		if entry.IsDir() && strings.HasPrefix(entry.Name(), kind+"-") && stampError == nil {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for len(names) > keep {
		index := 0
		if samePath(filepath.Join(root, names[0]), preserve) {
			index = 1
		}
		if index >= len(names) {
			return errors.New("无法在保留当前回滚备份的同时清理历史备份")
		}
		dir := filepath.Join(root, names[index])
		if err = rejectReparse(root, filepath.Join(dir, "placeholder")); err != nil {
			return err
		}
		if err = os.RemoveAll(dir); err != nil {
			return err
		}
		names = append(names[:index], names[index+1:]...)
	}
	return nil
}
