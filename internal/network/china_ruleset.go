package network

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rain/internal/platform"
	"time"
)

// Preparing the representation must never disable CN routing on older cores.
// Cancellation, unlike an unsupported compiler, stops the connection attempt.
func (t *TUN) prepareConfig(ctx context.Context, dir string, o TUNOptions) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (o.RoutingMode == "" || o.RoutingMode == "rule") && o.BypassChina {
		rules, err := cachedChinaDNSRuleSet(ctx, t.dir, dir, o.Binary, o.KernelPath, func() (string, error) {
			return prepareChinaDNSRuleSet(ctx, dir, o.Binary, o.KernelPath)
		})
		if err == nil {
			o.chinaRuleSetPath = rules
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		} else {
			t.log("国内规则预处理未成功，改用完整原始规则：" + err.Error())
		}
	}
	return TUNConfig(o)
}

// Compile exactly the current Xray CN asset with the installed bridge core.
// The active binary stays inside the owned TUN session. The optional disk cache
// is bound to exact asset/compiler contents, never a second country database.
func prepareChinaDNSRuleSet(ctx context.Context, dir, binary, kernelPath string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	china, err := chinaDNSRule(filepath.Join(filepath.Dir(kernelPath), "geosite.dat"))
	if err != nil {
		return "", err
	}
	source, err := json.Marshal(struct {
		Version int              `json:"version"`
		Rules   []map[string]any `json:"rules"`
	}{3, []map[string]any{china}})
	if err != nil {
		return "", err
	}
	sourcePath := filepath.Join(dir, "china-dns-source.json")
	if err = os.WriteFile(sourcePath, source, 0600); err != nil {
		return "", err
	}
	defer os.Remove(sourcePath)
	path := filepath.Join(dir, "china-dns.srs")
	compileCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(compileCtx, binary, "rule-set", "compile", sourcePath, "--output", path)
	platform.HideCommand(cmd)
	output, err := platform.OwnedCombinedOutput(cmd)
	if err != nil {
		os.Remove(path)
		return "", fmt.Errorf("国内规则编译失败：%w；%s", err, boundedOutput(output))
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxGeoSiteBytes {
		os.Remove(path)
		return "", fmt.Errorf("国内规则编译结果无效")
	}
	return path, nil
}
