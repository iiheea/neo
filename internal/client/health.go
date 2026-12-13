package client

import (
	"context"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/probe"
)

type healthState struct {
	cancel             context.CancelFunc
	generation         uint64
	next               time.Time
	failures, restarts int
	wantConnected      bool
	pending            string
	attempted          map[string]bool
	check              func(context.Context, int) error
	lastSession        time.Time
	nextPrune          time.Time
}

func (c *Controller) stopHealth() {
	if c.health.cancel != nil {
		c.health.cancel()
		c.health.cancel = nil
	}
	c.health.generation++
	c.health.pending = ""
	c.health.failures = 0
	c.health.next = time.Time{}
}

// Tick runs on the owner thread. No goroutine writes state or starts a core.
// With no backup nodes there is no recurring network health traffic.
func (c *Controller) tickHealth(now time.Time) {
	if c.check || c.maintenanceBusy {
		return
	}
	if c.switching != nil {
		c.tickNodeSwitch()
		return
	}
	if c.ingressBusy() {
		return
	}
	h := &c.health
	if !h.wantConnected {
		if h.cancel != nil {
			c.stopHealth()
		}
		return
	}
	if c.status.Phase == kernel.Stopping || c.status.Phase == kernel.Starting {
		return
	}
	if c.status.Phase == kernel.Idle {
		if h.pending != "" {
			if now.Before(h.next) {
				return
			}
			id := h.pending
			h.pending = ""
			for _, n := range c.state.Nodes {
				if n.ID != id || !c.state.NodeEnabled(n) {
					continue
				}
				next := c.state
				next.SelectedID = id
				if !c.commit(next) {
					h.wantConnected = false
					return
				}
				if err := c.startCore(n); err != nil {
					c.core.Log("备用连接启动失败：" + err.Error())
					h.wantConnected = false
				}
				return
			}
			c.core.Log("待连接的备用节点已不可用，停止自动切换")
			h.wantConnected = false
			return
		}
		if c.status.Error == "" {
			h.wantConnected = false
			return
		}
		if c.queueBackup(now) {
			return
		}
		if c.state.Settings.AutoRestartKernel && h.restarts < 3 {
			if n, ok := c.state.Selected(); ok && c.state.NodeEnabled(n) {
				h.restarts++
				h.pending = n.ID
				h.next = now.Add(time.Duration(1<<h.restarts) * time.Second)
				c.core.Log("内核异常退出，等待后尝试恢复")
				return
			}
		}
		h.wantConnected = false
		return
	}
	if c.status.Phase != kernel.Running {
		return
	}
	if !h.lastSession.Equal(c.status.Since) {
		h.lastSession = c.status.Since
		h.failures = 0
		h.next = now.Add(30 * time.Second)
	}
	if now.Sub(c.status.Since) >= time.Minute {
		h.restarts = 0
	}
	if len(c.state.Settings.BackupNodeIDs) == 0 || h.cancel != nil || now.Before(h.next) {
		return
	}
	h.next = now.Add(30 * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	h.cancel = cancel
	h.generation++
	generation, session := h.generation, c.status.Since
	port := c.state.Settings.HTTPPort
	check := h.check
	if check == nil {
		check = probe.CheckConnectivity
	}
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		err := check(ctx, port)
		// Deadline expiry is a genuine timeout; explicit cancellation is stale.
		if ctx.Err() == context.Canceled {
			return
		}
		c.post(func() {
			if h.generation != generation || !h.wantConnected || c.status.Phase != kernel.Running || !c.status.Since.Equal(session) {
				return
			}
			cancel()
			h.cancel = nil
			if err == nil {
				h.failures = 0
				return
			}
			h.failures++
			if h.failures < 2 {
				c.core.Log("代理连通性检查超时，将再次确认")
				return
			}
			if c.queueBackup(time.Now()) {
				c.core.Log("主节点连续连通性检查失败，按备用顺序切换")
				c.stopCoreAfterIngress()
			} else {
				c.core.Log("备用节点均已尝试或不可用，保留当前连接并停止自动切换")
				h.next = time.Now().Add(5 * time.Minute)
				h.failures = 0
			}
		})
	}()
}

func (c *Controller) queueBackup(now time.Time) bool {
	h := &c.health
	if h.attempted == nil {
		h.attempted = make(map[string]bool, 6)
	}
	if c.status.NodeID != "" {
		h.attempted[c.status.NodeID] = true
	}
	for _, id := range c.state.Settings.BackupNodeIDs {
		if id == c.state.SelectedID || h.attempted[id] {
			continue
		}
		if node, ok := c.healthNode(id); ok {
			h.attempted[node.ID] = true
			h.pending, h.next = node.ID, now
			h.failures = 0
			return true
		}
	}
	return false
}

func (c *Controller) healthNode(id string) (model.Node, bool) {
	for _, n := range c.state.Nodes {
		if n.ID == id && c.state.NodeEnabled(n) {
			return n, true
		}
	}
	return model.Node{}, false
}
