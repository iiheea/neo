package importer

import (
	"errors"
	"rain/internal/model"
	"strings"
)

// AppState.IsProviderPlaceholder: a provider error disguised as a node list
// must not overwrite working cached nodes. Manual loopback nodes remain valid.
func ValidateFetchedNodes(nodes []model.Node) error {
	local := 0
	for _, n := range nodes {
		switch strings.ToLower(n.Server) {
		case "127.0.0.1", "::1", "localhost":
			local++
		}
		for _, hint := range []string{"设备过多", "请去官网", "获取新订阅", "使用说明"} {
			if strings.Contains(n.Name, hint) {
				return errors.New("订阅返回商家提示节点，原节点已保留，请检查订阅状态")
			}
		}
	}
	if len(nodes) > 0 && local == len(nodes) {
		return errors.New("订阅返回的节点全部指向本机，原节点已保留")
	}
	return nil
}
