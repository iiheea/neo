package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"rain/internal/model"
)

// ExportConfig is intentionally an explicit user-requested credential export.
// The caller obtains a destination from a Save dialog before calling this.
func ExportConfig(ctx context.Context, path string, state model.State) error {
	b, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > 16<<20 {
		return errors.New("配置超过 16 MB，未导出")
	}
	return writeExport(ctx, path, b)
}

type Diagnostic struct {
	Format            string            `json:"format"`
	Version           string            `json:"version"`
	At                time.Time         `json:"at"`
	OS                string            `json:"os"`
	Arch              string            `json:"arch"`
	GoVersion         string            `json:"goVersion"`
	Nodes             int               `json:"nodes"`
	Subscriptions     int               `json:"subscriptions"`
	Protocols         map[string]int    `json:"protocols"`
	Connected         bool              `json:"connected"`
	Logs              int               `json:"logEntries"`
	WorkingSet        uint64            `json:"workingSetBytes,omitempty"`
	PrivateWorkingSet uint64            `json:"privateWorkingSetBytes"`
	PrivateCommit     uint64            `json:"privateCommitBytes,omitempty"`
	KernelVersions    map[string]string `json:"kernelVersions,omitempty"`
}

// Diagnostics contain only a typed allowlist. Raw log lines, state JSON,
// subscription addresses, node names/IDs/servers and paths never enter them.
func ExportDiagnostic(ctx context.Context, path string, d Diagnostic) error {
	d.Format = "Rain-Go diagnostic/1"
	d.Version = Version
	d.At = time.Now()
	d.OS = runtime.GOOS
	d.Arch = runtime.GOARCH
	d.GoVersion = runtime.Version()
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > 1<<20 {
		return errors.New("诊断摘要超过大小限制")
	}
	return writeExport(ctx, path, b)
}

func writeExport(ctx context.Context, path string, b []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if path == "" || !filepath.IsAbs(path) {
		return errors.New("请选择完整导出路径")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".rain-export-*")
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
	if err = ctx.Err(); err != nil {
		return err
	}
	return replaceExport(tmp, path)
}
