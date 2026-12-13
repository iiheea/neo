package client

import (
	"context"

	"rain/internal/kernel"
	"rain/internal/probe"
)

type ExitView struct {
	probe.Exit
	Checking bool
	Failed   bool
	Previous bool
}

func (c *Controller) syncExit(previous kernel.Status) {
	if c.status.Phase != kernel.Running {
		if c.exitCancel != nil {
			c.exitCancel()
			c.exitCancel = nil
		}
		c.exitGeneration++
		c.exit = ExitView{}
		return
	}
	// The timestamp distinguishes two sessions using the same node. A result
	// from the stopped session is never reused after reconnecting.
	if previous.Phase != kernel.Running || previous.NodeID != c.status.NodeID || !previous.Since.Equal(c.status.Since) {
		c.exit = ExitView{}
		c.startExitCheck()
	}
}

func (c *Controller) startExitCheck() {
	if c.check {
		return
	}
	if c.exitCancel != nil {
		c.exitCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.exitCancel = cancel
	c.exitGeneration++
	generation := c.exitGeneration
	previous := c.exit.Exit
	c.exit = ExitView{Exit: previous, Checking: true, Previous: previous.IP != ""}
	port := c.state.Settings.HTTPPort
	// Close waits for all owned network cleanup, including replaced sessions.
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		result, err := c.exitProbe(ctx, port)
		if ctx.Err() != nil {
			return
		}
		c.post(func() {
			if generation != c.exitGeneration || c.status.Phase != kernel.Running {
				return
			}
			cancel()
			c.exitCancel = nil
			c.exit = ExitView{Exit: result, Failed: err != nil}
			if err != nil && previous.IP != "" {
				c.exit.Exit, c.exit.Previous = previous, true
			}
			if err != nil {
				c.core.Log("当前会话出口验证失败；未使用本机 IP 或历史位置代替：" + err.Error())
			} else {
				c.core.Log("当前会话已通过代理完成 HTTPS 出口验证")
			}
		})
	}()
}
