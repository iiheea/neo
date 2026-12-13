package client

import (
	"fmt"
	"reflect"
	"strings"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
)

func (c *Controller) validateSettingsChange(s model.Settings) error {
	if c.switching != nil {
		return fmt.Errorf("正在切换节点，请稍候再修改设置")
	}
	if err := s.Validate(); err != nil {
		return err
	}
	for _, id := range s.BackupNodeIDs {
		found := false
		for _, n := range c.state.Nodes {
			if n.ID == id {
				found = true
				if !c.state.NodeEnabled(n) {
					return fmt.Errorf("备用节点所属订阅已停用")
				}
				break
			}
		}
		if !found {
			return fmt.Errorf("备用节点已被删除，请重新选择")
		}
	}
	if c.status.Phase != kernel.Idle && (s.DNS != c.state.Settings.DNS || s.BypassChina != c.state.Settings.BypassChina || !reflect.DeepEqual(s.CoreMap, c.state.Settings.CoreMap)) {
		return fmt.Errorf("请先断开连接再修改 DNS、规则和内核映射")
	}
	return nil
}

// SaveBehaviorSettings is the UI-facing name; SaveSettings owns validation,
// atomic persistence and reversible operating-system preferences for all callers.
func (c *Controller) SaveBehaviorSettings(s model.Settings) bool {
	return c.SaveSettings(s.Copy())
}

func (c *Controller) settingsApplied(before model.Settings) {
	if !reflect.DeepEqual(before.BackupNodeIDs, c.state.Settings.BackupNodeIDs) || before.AutoRestartKernel != c.state.Settings.AutoRestartKernel {
		c.stopHealth()
		c.health.attempted = nil
		c.health.restarts = 0
	}
	if before.RetentionDays() != c.state.Settings.RetentionDays() {
		c.health.nextPrune = time.Time{}
		if !c.check {
			c.core.UpdateLogRetention(c.state.Settings.RetentionDays())
		}
	}
}

// Persistent update records are bounded by both count and retention. Unchanged
// checks never write the file; the in-memory kernel ring is already capped.
func (c *Controller) tickLogRetention(now time.Time) {
	if c.check || now.Before(c.health.nextPrune) {
		return
	}
	c.health.nextPrune = now.Add(time.Hour)
	c.core.PruneLogHistory()
	cutoff := now.Add(-time.Duration(c.state.Settings.RetentionDays()) * 24 * time.Hour)
	records := c.state.SubscriptionRecords
	firstExpired := -1
	for i, r := range records {
		if !r.Start.IsZero() && r.Start.Before(cutoff) {
			firstExpired = i
			break
		}
	}
	if firstExpired < 0 {
		return
	}
	next := c.state
	next.SubscriptionRecords = append([]model.SubscriptionRecord(nil), records[:firstExpired]...)
	for _, r := range records[firstExpired:] {
		if r.Start.IsZero() || !r.Start.Before(cutoff) {
			next.SubscriptionRecords = append(next.SubscriptionRecords, r)
		}
	}
	c.commit(next)
}

func (c *Controller) SaveBackups(ids []string) bool {
	s := c.state.Settings.Copy()
	s.BackupNodeIDs = append([]string(nil), ids...)
	for _, id := range ids {
		if id == c.state.SelectedID {
			alreadySaved := false
			for _, saved := range c.state.Settings.BackupNodeIDs {
				if saved == id {
					alreadySaved = true
					break
				}
			}
			if !alreadySaved {
				c.notice("当前主节点不能作为备用节点", true)
				return false
			}
		}
	}
	return c.SaveBehaviorSettings(s)
}

func (c *Controller) ResetSettings() bool {
	if c.status.Phase != kernel.Idle {
		c.notice("请先断开连接再恢复设置", false)
		return false
	}
	s := model.Default().Settings
	// The installed, validated binary is retained; reset must not strand nodes.
	s.KernelPath = c.state.Settings.KernelPath
	return c.SaveBehaviorSettings(s)
}

func (c *Controller) SaveDNS(value string) bool {
	s := c.state.Settings.Copy()
	s.DNS = strings.TrimSpace(value)
	return c.SaveBehaviorSettings(s)
}
