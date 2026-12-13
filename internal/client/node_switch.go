package client

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
)

type nodeSwitch struct {
	old, target               model.Node
	cancel                    context.CancelFunc
	phase                     string
	oldSettings, nextSettings *model.Settings
}

func (c *Controller) cancelNodeSwitch() {
	if s := c.switching; s != nil {
		c.core.Log("节点或代理模式切换已取消")
		s.cancel()
		if s.oldSettings != nil {
			next := c.state
			next.Settings = s.oldSettings.Copy()
			c.commit(next)
		}
		c.switching = nil
	}
}

// Keep the working connection until the exact target has passed a real proxy
// request. One worker owns validation; all session and saved-state changes
// remain on the controller thread. Ordinary reconnect also works with TUN.
func (c *Controller) beginNodeSwitch(id string) {
	if c.check || c.maintenanceBlocked() {
		return
	}
	if id == c.status.NodeID {
		return
	}
	if c.switching != nil || c.ingressBusy() || c.busy || c.probeCancel != nil || c.nodeExitCleaning() {
		c.notice("请等待当前操作完成再切换节点", false)
		return
	}
	var target, old model.Node
	for _, n := range c.state.Nodes {
		if n.ID == id {
			target = n
		}
		if n.ID == c.status.NodeID {
			old = n
		}
	}
	if target.ID == "" || !c.state.NodeEnabled(target) {
		c.notice("这个节点不存在或所属订阅已停用", false)
		return
	}
	if old.ID == "" {
		old = c.runningNode()
	}
	if old.ID == "" {
		c.notice("当前连接信息已变化，请重新连接", false)
		return
	}
	c.stopHealth()
	c.health.wantConnected = true
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s := &nodeSwitch{old: old, target: target, cancel: cancel, phase: "checking"}
	c.switching = s
	c.core.Log("开始切换节点，先验证目标实际连通性")
	settings := c.state.Settings.Copy()
	if !settings.TUN && c.core.CanSwitchFast() && c.switchProbe == nil {
		c.prepareFastNodeSwitch(ctx, s, settings)
		return
	}
	check := c.switchProbe
	if check == nil {
		check = probe.CheckNodeConnectivity
	}
	c.notice("正在验证目标节点", false)
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		defer cancel()
		err := check(ctx, target, settings, filepath.Join(c.dir, "switch-check"))
		c.post(func() {
			if c.switching != s {
				return
			}
			if err != nil {
				c.switching = nil
				c.core.Log(fmt.Sprintf("切换节点验证失败，原连接保持：%v", err))
				c.notice("目标节点不可用，已保留当前连接", false)
				return
			}
			// Re-resolve after the asynchronous check: a concurrent subscription
			// publication may have removed or replaced the candidate.
			valid := false
			for _, n := range c.state.Nodes {
				if n.ID == target.ID && c.state.NodeEnabled(n) {
					valid = true
				}
			}
			if !valid || c.status.Phase != kernel.Running || c.status.NodeID != old.ID {
				c.switching = nil
				c.core.Log("节点切换已取消：节点信息或连接已变化")
				c.notice("节点信息已变化，已取消切换", false)
				return
			}
			s.phase = "stopping"
			c.notice("正在切换节点", false)
			c.stopCoreAfterIngress()
		})
	}()
}

func (c *Controller) tickNodeSwitch() {
	s := c.switching
	if s == nil || s.phase == "checking" || c.ingressBusy() {
		return
	}
	switch s.phase {
	case "stopping":
		if c.status.Phase != kernel.Idle {
			return
		}
		if _, ok := c.healthNode(s.target.ID); !ok {
			c.restoreSwitch(s)
			return
		}
		next := c.state
		next.SelectedID = s.target.ID
		if s.nextSettings != nil {
			next.Settings = s.nextSettings.Copy()
		}
		if !next.NodeEnabled(s.target) || !c.commit(next) {
			c.restoreSwitch(s)
			return
		}
		s.phase = "starting"
		if err := c.startCore(s.target); err != nil {
			c.core.Log("目标节点启动失败：" + err.Error())
			c.restoreSwitch(s)
		}
	case "starting":
		if c.status.Phase == kernel.Running && !c.network.Busy {
			c.confirmNodeSwitch(s, false)
		} else if c.status.Phase == kernel.Idle {
			c.restoreSwitch(s)
		}
	case "undoing":
		if c.status.Phase == kernel.Idle {
			c.restoreSwitch(s)
		}
	case "restoring":
		if c.status.Phase == kernel.Running && !c.network.Busy {
			c.confirmNodeSwitch(s, true)
		} else if c.status.Phase == kernel.Idle {
			c.switching = nil
			c.health.wantConnected = false
			c.notice("恢复连接失败，请查看日志", true)
		}
	}
}

func (c *Controller) restoreSwitch(s *nodeSwitch) {
	c.core.Log("节点切换未完成，正在恢复原节点")
	next := c.state
	next.SelectedID = s.old.ID
	if s.oldSettings != nil {
		next.Settings = s.oldSettings.Copy()
	}
	if !next.NodeEnabled(s.old) || !c.commit(next) {
		c.switching = nil
		c.health.wantConnected = false
		c.notice("无法恢复原节点，请查看日志", true)
		return
	}
	s.phase = "restoring"
	if err := c.startCore(s.old); err != nil {
		c.core.Log("恢复原节点失败：" + err.Error())
		c.switching = nil
		c.health.wantConnected = false
		c.notice("无法恢复原节点，请查看日志", true)
	}
}

func (c *Controller) confirmNodeSwitch(s *nodeSwitch, restoring bool) {
	s.phase = "confirming"
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	s.cancel = cancel
	check := c.switchIngressProbe
	if check == nil {
		check = probe.CheckConnectivity
	}
	port, session := c.state.Settings.HTTPPort, c.status.Since
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		defer cancel()
		err := check(ctx, port)
		c.post(func() {
			if c.switching != s {
				return
			}
			if c.status.Phase != kernel.Running || !c.status.Since.Equal(session) {
				err = fmt.Errorf("目标连接在确认前退出")
			}
			if err != nil {
				c.core.Log("切换后实际请求失败：" + err.Error())
				if restoring {
					c.switching = nil
					c.health.wantConnected = false
					c.notice("原节点当前也不可用，请查看日志", true)
				} else {
					s.phase = "undoing"
				}
				c.stopCoreAfterIngress()
				return
			}
			c.switching = nil
			c.health.wantConnected = true
			c.health.attempted = nil
			c.health.restarts = 0
			message := "节点已切换"
			if s.nextSettings != nil {
				message = "代理模式已切换"
			}
			if restoring {
				message = "切换失败，已恢复原节点"
				if s.nextSettings != nil {
					message = "切换失败，已恢复原代理模式"
				}
			}
			c.notice(message, false)
			c.core.Log(message)
		})
	}()
}

func (c *Controller) beginRoutingReload(next model.Settings) bool {
	if next.RoutingMode == c.state.Settings.RoutingMode {
		return true
	}
	if err := c.validateSettingsChange(next); err != nil {
		c.notice(err.Error(), true)
		return false
	}
	n, ok := c.healthNode(c.status.NodeID)
	if !ok {
		n = c.runningNode()
		ok = n.ID != ""
	}
	if !ok {
		c.notice("当前节点已不可用", true)
		return false
	}
	c.stopHealth()
	c.health.wantConnected = true
	_, cancel := context.WithCancel(context.Background())
	old := c.state.Settings.Copy()
	c.switching = &nodeSwitch{old: n, target: n, cancel: cancel, phase: "stopping", oldSettings: &old, nextSettings: &next}
	c.notice("正在切换代理模式", false)
	c.core.Log("开始切换代理模式")
	c.stopCoreAfterIngress()
	return true
}

func (c *Controller) prepareFastNodeSwitch(ctx context.Context, s *nodeSwitch, settings model.Settings) {
	check := c.switchIngressProbe
	if check == nil {
		check = probe.CheckConnectivity
	}
	c.notice("正在验证目标节点", false)
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		defer s.cancel()
		prepared, err := c.core.PrepareSwitch(ctx, s.target, settings, kernel.OptionsFromSettings(settings), check)
		if prepared != nil {
			defer prepared.Close()
		}
		applied := make(chan struct{})
		c.post(func() {
			defer close(applied)
			if c.switching != s {
				return
			}
			defer func() { c.switching = nil }()
			if ctx.Err() != nil {
				c.core.Log("无感切换已取消，原连接保持")
				return
			}
			if err != nil {
				c.core.Log("无感切换未完成，原连接保持：" + err.Error())
				c.notice("切换未完成，已保留当前连接", false)
				return
			}
			if _, ok := c.healthNode(s.target.ID); !ok || c.status.Phase != kernel.Running || c.status.NodeID != s.old.ID {
				c.core.Log("无感切换已取消：节点信息或连接已变化")
				return
			}
			next := c.state
			next.SelectedID = s.target.ID
			if !c.commit(next) {
				return
			}
			if err := prepared.Activate(); err != nil {
				next.SelectedID = s.old.ID
				c.commit(next)
				c.core.Log("无感切换提交失败：" + err.Error())
				c.notice("切换未完成，已保留当前连接", false)
				return
			}
			if c.ingress != nil {
				node := s.target
				c.ingress.node.Store(&node)
			}
			c.health.wantConnected = true
			c.health.attempted = nil
			c.health.restarts = 0
			c.notice("节点已切换", false)
			c.core.Log("节点无感切换完成，原有连接保留")
		})
		select {
		case <-applied:
		case <-ctx.Done():
		}
	}()
}
