package store

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"rain/internal/model"
)

const maxStateSize = 16 << 20

func Load(dir string) (model.State, error) {
	s, _, err := LoadGuarded(dir)
	return s, err
}

// Guard ties writes to the exact file this process loaded. A newly appearing
// account or an external edit must never be replaced by stale in-memory data.
// It is owned by the controller's serialized event loop, not the render loop.
type Guard struct {
	dir    string
	exists bool
	digest [32]byte
}

func LoadGuarded(dir string) (model.State, *Guard, error) {
	s := model.Default()
	g := &Guard{dir: dir}
	f, err := os.Open(filepath.Join(dir, "state.json"))
	if errors.Is(err, os.ErrNotExist) {
		if accountPreviouslyPresent(dir) {
			return s, g, fmt.Errorf("检测到已有 Rain 账号记录，但当前无法读取 state.json；已停止启动以保护原数据")
		}
		return s, g, nil
	}
	if err != nil {
		return s, g, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxStateSize+1))
	if err != nil {
		return s, g, err
	}
	if len(b) > maxStateSize {
		return s, g, fmt.Errorf("配置文件超过 16 MB")
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return model.Default(), g, fmt.Errorf("配置读取失败，原文件已保留：%w", err)
	}
	if s.Version != 1 {
		return model.Default(), g, fmt.Errorf("不支持此版本的配置，原文件已保留")
	}
	if err = s.Settings.Validate(); err != nil {
		return model.Default(), g, err
	}
	seen := make(map[string]bool)
	for i := range s.Nodes {
		if err = s.Nodes[i].Normalize(); err != nil {
			return model.Default(), g, fmt.Errorf("配置中的节点无效：%w", err)
		}
		if seen[s.Nodes[i].ID] {
			return model.Default(), g, fmt.Errorf("配置中的节点重复")
		}
		seen[s.Nodes[i].ID] = true
	}
	s.RepairSelection()
	if len(s.SubscriptionRecords) > model.MaxSubscriptionRecords {
		s.SubscriptionRecords = s.SubscriptionRecords[:model.MaxSubscriptionRecords]
	}
	g.exists, g.digest = true, sha256.Sum256(b)
	return s, g, nil
}

// A missing file is a first run only when there is no evidence of an existing
// account. In particular an OS/file-system visibility failure is not a reset.
func accountPreviouslyPresent(dir string) bool {
	if entries, err := os.ReadDir(dir); err == nil {
		for _, entry := range entries {
			if entry.Name() == "state.json" {
				return true
			}
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "startup.json")); err == nil && len(b) <= 16<<10 {
		var previous struct {
			Nodes         int `json:"nodes"`
			Subscriptions int `json:"subscriptions"`
		}
		if json.Unmarshal(b, &previous) == nil && (previous.Nodes > 0 || previous.Subscriptions > 0) {
			return true
		}
	}
	backups, err := os.ReadDir(filepath.Join(dir, "backups"))
	if err != nil {
		return false
	}
	for _, backup := range backups {
		if !backup.IsDir() {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, "backups", backup.Name(), "data", "state.json")); err == nil && info.Size() > 0 {
			return true
		}
	}
	return false
}

func (g *Guard) Validate() error {
	if g == nil {
		return fmt.Errorf("缺少配置读取记录，拒绝覆盖保存")
	}
	b, err := os.ReadFile(filepath.Join(g.dir, "state.json"))
	missing := errors.Is(err, os.ErrNotExist)
	if err != nil && !missing {
		return err
	}
	if g.exists == missing || (!missing && sha256.Sum256(b) != g.digest) {
		return fmt.Errorf("磁盘配置已变化，已停止保存以保护原数据；请重新打开 Rain")
	}
	return nil
}

func (g *Guard) Fingerprint() (bool, string) {
	if g == nil {
		return false, ""
	}
	return g.exists, fmt.Sprintf("%x", g.digest)
}

func (g *Guard) Save(s model.State) error {
	if err := g.Validate(); err != nil {
		return err
	}
	if err := s.Settings.Validate(); err != nil {
		return err
	}
	written, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := saveBytes(g.dir, written); err != nil {
		return err
	}
	g.exists, g.digest = true, sha256.Sum256(written)
	return nil
}

// Save replaces the previous state only after a complete, flushed write.
func Save(dir string, s model.State) error {
	if err := s.Settings.Validate(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return saveBytes(dir, b)
}

func saveBytes(dir string, b []byte) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".state-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return ReplaceFile(tmp, filepath.Join(dir, "state.json"))
}
