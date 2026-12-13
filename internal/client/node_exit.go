package client

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"time"

	"rain/internal/model"
	"rain/internal/probe"
)

type NodeExitResult struct {
	probe.Exit
	CheckedAt time.Time
	Failed    bool
}

type nodeExitState struct {
	cancel      context.CancelFunc
	workerDone  chan struct{}
	generation  uint64
	done, total int
	results     map[string]NodeExitResult
}

// CheckNodeExits resolves identities against the current source instead of
// accepting copied nodes from an old page. A single worker bounds CPU/memory.
func (c *Controller) CheckNodeExits(ids []string) {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("界面预览不会执行出口检测", false)
		return
	}
	if c.nodeExits.cancel != nil {
		c.cancelNodeExits()
		c.notice("已停止出口检测", false)
		return
	}
	if c.nodeExitCleaning() {
		c.notice("正在结束上次检测，请稍候", false)
		return
	}
	if c.probeCancel != nil {
		c.notice("请先停止测速", false)
		return
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	var nodes []model.Node
	for _, n := range c.filteredNodes() {
		old := c.nodeExits.results[n.ID]
		if wanted[n.ID] && c.state.NodeEnabled(n) && (old.IP == "" || old.Failed || time.Since(old.CheckedAt) > 15*time.Minute) {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		c.notice("没有需要检测的节点", false)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.nodeExits.cancel = cancel
	c.nodeExits.workerDone = make(chan struct{})
	workerDone := c.nodeExits.workerDone
	c.nodeExits.generation++
	generation := c.nodeExits.generation
	c.nodeExits.done, c.nodeExits.total = 0, len(nodes)
	c.core.Log(fmt.Sprintf("开始节点出口检测 · %d 个节点", len(nodes)))
	settings := c.state.Settings.Copy()
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		defer close(workerDone)
		for _, n := range nodes {
			if ctx.Err() != nil {
				return
			}
			value, err := c.nodeExitProbe(ctx, n, settings, filepath.Join(c.dir, "probes"))
			if ctx.Err() != nil {
				return
			}
			result := NodeExitResult{Exit: value, CheckedAt: time.Now(), Failed: err != nil}
			c.post(func() {
				if c.nodeExits.generation != generation {
					return
				}
				live := false
				for _, current := range c.state.Nodes {
					if current.ID == n.ID && c.state.NodeEnabled(current) {
						live = true
						break
					}
				}
				if live {
					results := maps.Clone(c.nodeExits.results)
					if results == nil {
						results = map[string]NodeExitResult{}
					}
					results[n.ID] = result
					c.nodeExits.results = results
				}
				c.nodeExits.done++
				if err != nil {
					c.core.Log("节点出口检测失败：" + err.Error())
				}
			})
		}
		c.post(func() {
			if c.nodeExits.generation != generation {
				return
			}
			cancel()
			c.nodeExits.cancel = nil
			c.core.Log(fmt.Sprintf("节点出口检测完成 · %d / %d 已处理", c.nodeExits.done, c.nodeExits.total))
			c.notice("出口检测完成", false)
		})
	}()
	c.invalidate()
}

func (c *Controller) nodeExitCleaning() bool {
	if c.nodeExits.workerDone == nil {
		return false
	}
	select {
	case <-c.nodeExits.workerDone:
		return false
	default:
		return true
	}
}

func (c *Controller) cancelNodeExits() {
	if c.nodeExits.cancel != nil {
		c.core.Log(fmt.Sprintf("节点出口检测已取消 · %d / %d 已处理", c.nodeExits.done, c.nodeExits.total))
		c.nodeExits.cancel()
		c.nodeExits.cancel = nil
	}
	c.nodeExits.generation++
	c.invalidate()
}

func (c *Controller) pruneNodeExits(next model.State) {
	if len(c.nodeExits.results) == 0 {
		return
	}
	results := make(map[string]NodeExitResult, min(len(c.nodeExits.results), len(next.Nodes)))
	for _, n := range next.Nodes {
		if value, ok := c.nodeExits.results[n.ID]; ok && next.NodeEnabled(n) {
			results[n.ID] = value
		}
	}
	c.nodeExits.results = results
}
