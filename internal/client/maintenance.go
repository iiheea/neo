package client

import "rain/internal/kernel"

// This is an installation precondition, not a failed check or download.
type MaintenanceBlockedError struct{ Reason string }

func (e *MaintenanceBlockedError) Error() string { return e.Reason }

func (c *Controller) CanMaintain() bool {
	return c.maintenanceBlockReason("app") == ""
}

func (c *Controller) maintenanceBlockReason(kind string) string {
	if c.maintenanceBusy {
		return "请等待当前安装完成"
	}
	switch kind {
	case "mihomo":
		// The current runtime uses Xray for nodes and sing-box for TUN;
		// no running session or probe consumes this optional executable.
		return ""
	case "sing":
		if c.network.TUN || c.network.Busy || c.ingressBusy() {
			return "请先关闭 TUN 并等待网络切换完成"
		}
		return ""
	case "xray", "app", "clean-tun":
		if c.switching != nil || c.status.Phase != kernel.Idle || c.health.wantConnected {
			return "请先断开连接"
		}
		if c.probeCancel != nil || c.nodeExitCleaning() || c.busy || c.ingressBusy() || c.network.TUN {
			return "请先停止测速、订阅及网络任务"
		}
		return ""
	default:
		return "未知维护操作"
	}
}

// Acquired on the owner thread immediately before replacing files. Existing
// controller entry points refuse new work until SetMaintenanceBusy(false).
func (c *Controller) BeginMaintenance(kind string) error {
	if reason := c.maintenanceBlockReason(kind); reason != "" {
		return &MaintenanceBlockedError{Reason: reason}
	}
	c.maintenanceBusy = true
	return nil
}

// The owner thread locks only the short installation phase, not downloads.
// Work already running is never interrupted to replace a binary underneath it.
func (c *Controller) SetMaintenanceBusy(busy bool) bool {
	if busy {
		if err := c.BeginMaintenance("app"); err != nil {
			c.notice(err.Error(), false)
			return false
		}
		return true
	}
	c.maintenanceBusy = busy
	return true
}
func (c *Controller) maintenanceBlocked() bool {
	if !c.maintenanceBusy {
		return false
	}
	c.notice("正在安装更新，请稍候", false)
	return true
}
