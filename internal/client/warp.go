package client

import (
	"context"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/warp"
)

func (c *Controller) RegisterWARP() {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.modalError = "画面预览不会注册 WARP"
		c.invalidate()
		return
	}
	if c.busy {
		c.notice("请等待当前操作完成", false)
		return
	}
	ctx, token := c.beginNetwork("warp")
	c.core.Log("开始 WARP 注册")
	c.modalError = ""
	c.invalidate()
	proxy := 0
	if c.status.Phase == kernel.Running {
		proxy = c.state.Settings.SOCKSPort
	}
	register := c.warpRegister
	if register == nil {
		register = func(ctx context.Context, proxy int) (model.Node, error) {
			r := warp.New(proxy)
			defer r.Close()
			return r.Register(ctx)
		}
	}
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		node, err := register(ctx, proxy)
		c.post(func() {
			if !c.finishNetwork(token) {
				return
			}
			if err != nil {
				c.core.Log("WARP 注册失败：" + err.Error())
				c.modalError = "注册失败，请查看日志"
				c.invalidate()
				return
			}
			if len(c.state.Nodes) >= 5000 {
				c.modalError = "目前最多保存 5000 个节点"
				c.core.Log("WARP 注册未保存：" + c.modalError)
				c.invalidate()
				return
			}
			next := c.state
			next.Nodes = append(append([]model.Node(nil), c.state.Nodes...), node)
			next.RepairSelection()
			if c.commit(next) {
				c.core.Log("WARP 注册完成，节点已添加")
				c.modal = ""
				c.notice("WARP 节点已添加", false)
			}
		})
	}()
}
