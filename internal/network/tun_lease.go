package network

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type tunLease struct {
	PID         int    `json:"pid"`
	Started     int64  `json:"started"`
	AdapterName string `json:"adapterName"`
	AdapterGUID string `json:"adapterGuid,omitempty"`
	SessionDir  string `json:"sessionDir"`
}

func tunAdapterName(dir string) string {
	abs, _ := filepath.Abs(dir)
	sum := sha256.Sum256([]byte(strings.ToLower(filepath.Clean(abs))))
	return TUNName + "-" + hex.EncodeToString(sum[:4])
}
func tunLeasePath(dir string) string { return filepath.Join(dir, "tun-lease.json") }
func saveTunLease(dir string, lease tunLease) error {
	b, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tun-lease-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return replaceLeaseFile(name, tunLeasePath(dir))
}

func readTunLease(dir string) (tunLease, error) {
	f, err := os.Open(tunLeasePath(dir))
	if err != nil {
		return tunLease{}, err
	}
	defer f.Close()
	return decodeTunLease(f)
}

func decodeTunLease(r io.Reader) (tunLease, error) {
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return tunLease{}, err
	}
	if len(b) > limit {
		return tunLease{}, fmt.Errorf("TUN 恢复记录过大，已保留")
	}
	var lease tunLease
	if err := json.Unmarshal(b, &lease); err != nil {
		return tunLease{}, fmt.Errorf("TUN 恢复记录无效，已保留：%w", err)
	}
	if lease.PID <= 0 || lease.Started <= 0 || lease.AdapterName == "" || lease.SessionDir == "" {
		return tunLease{}, fmt.Errorf("TUN 恢复记录身份不完整，已保留")
	}
	return lease, nil
}

// An old stop or recovery must never consume a later session's journal.
func checkTunLease(dir string, expected tunLease) error {
	lease, err := readTunLease(dir)
	if err != nil {
		return err
	}
	return matchTunLease(lease, expected)
}

func matchTunLease(lease, expected tunLease) error {
	if lease != expected {
		return fmt.Errorf("TUN 恢复记录已变化，未清理其他会话")
	}
	return nil
}

// CleanupTUN only recovers abandoned ingress. Live owners are never stopped.
func CleanupTUN(ctx context.Context, dir string) error {
	lease, err := readTunLease(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if lease.AdapterName != tunAdapterName(dir) {
		return fmt.Errorf("TUN 恢复记录不属于当前目录，未更改网络")
	}
	if newProxyBackend().alive(lease.PID, lease.Started) {
		return fmt.Errorf("TUN 仍由正在运行的 Rain 实例持有")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	session, err := filepath.Abs(lease.SessionDir)
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Dir(session), filepath.Clean(absDir)) || !strings.HasPrefix(filepath.Base(session), "tun-session-") {
		return fmt.Errorf("TUN 临时目录记录无效，未执行清理")
	}
	if err = cleanupOwnedTUN(ctx, lease.AdapterName, lease.AdapterGUID); err != nil {
		return err
	}
	if err = checkTunLease(dir, lease); err != nil {
		return err
	}
	if err = os.RemoveAll(session); err != nil {
		return err
	}
	return removeMatchingTunLease(dir, lease)
}
