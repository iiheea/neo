package client

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"time"

	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/network"
	"rain/internal/probe"
)

// NetworkView is actual ingress state, separate from the user's saved intent.
// Only the controller owner publishes it; OS operations run on one worker.
type NetworkView struct {
	Busy, SystemProxy, TUN bool
	Error                  string
}
type ingressCommand struct {
	kind     string
	on       bool
	settings model.Settings
}
type ingressSession struct {
	cancel      context.CancelFunc
	done        chan struct{}
	commands    chan ingressCommand
	generation  uint64
	repairProxy atomic.Bool
	node        atomic.Pointer[model.Node]
}

func (c *Controller) ingressBusy() bool {
	if c.ingress == nil {
		return c.network.Busy
	}
	select {
	case <-c.ingress.done:
		return false
	default:
	}
	if c.network.Busy {
		return true
	}
	return c.status.Phase != kernel.Running
}
func (c *Controller) cancelIngress() {
	if c.ingress != nil {
		c.ingress.cancel()
	}
}

// The transport must stay alive until ingress has been restored. Otherwise
// Windows still points at a closed HTTP port/TUN for the cleanup interval.
func (c *Controller) stopCoreAfterIngress() {
	if c.ingress != nil {
		select {
		case <-c.ingress.done:
		default:
			c.ingress.cancel()
			return
		}
	}
	c.core.Stop()
}

func (c *Controller) waitIngressCleanup() {
	if c.ingress != nil {
		c.ingress.cancel()
		<-c.ingress.done
	}
}

func (c *Controller) updateIngressPreferences(s model.Settings) {
	if c.ingress != nil {
		c.ingress.repairProxy.Store(s.AutoRepairProxy)
	}
}

func (c *Controller) startCore(n model.Node) error {
	if c.network.Busy {
		return fmt.Errorf("正在恢复网络，请稍候")
	}
	if c.ingress != nil {
		select {
		case <-c.ingress.done:
		default:
			return fmt.Errorf("正在恢复网络，请稍候")
		}
	}
	s := c.state.Settings.Copy()
	if err := network.NewProxyLease(c.dir, s.HTTPPort, s.SOCKSPort).RecoverOrphaned(); err != nil {
		return err
	}
	if s.TUN && !network.Elevated() {
		return fmt.Errorf("启用 TUN 需要管理员权限")
	}
	c.core.Log("开始连接（" + n.Protocol + "）")
	if err := c.core.StartWithOptions(n, s, kernel.OptionsFromSettings(s)); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.ingressGeneration++
	session := &ingressSession{cancel: cancel, done: make(chan struct{}), commands: make(chan ingressCommand, 1), generation: c.ingressGeneration}
	session.repairProxy.Store(s.AutoRepairProxy)
	session.node.Store(&n)
	c.ingress = session
	c.network = NetworkView{Busy: true}
	c.networkJobs.Add(1)
	go c.runIngress(ctx, session, s, n)
	c.invalidate()
	return nil
}

func (c *Controller) publishIngress(session *ingressSession, v NetworkView, err error) {
	c.post(func() {
		if c.ingress != session {
			return
		}
		c.network = v
		if err != nil {
			c.network.Error = err.Error()
			c.health.wantConnected = false
			c.notice("网络接管失败，请查看日志", true)
			c.core.Log(err.Error())
		}
		c.invalidate()
	})
}

func (c *Controller) runIngress(ctx context.Context, session *ingressSession, s model.Settings, node model.Node) {
	defer c.networkJobs.Done()
	defer close(session.done)
	defer session.cancel()
	lease := network.NewProxyLease(c.dir, s.HTTPPort, s.SOCKSPort)
	// Keep the exact stopped session if Windows defers interface removal.
	tun := c.tun
	if err := tun.Recover(ctx); err != nil {
		// This worker never took ownership. In particular it must not stop
		// a live bridge or repeat a failed cleanup in its defer.
		c.core.Stop()
		c.publishIngress(session, NetworkView{}, err)
		return
	}
	state := NetworkView{Busy: true}
	var failure error
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 15*time.Second)
		defer done()
		if err := tun.Stop(cleanup); err != nil {
			c.core.Log("TUN 恢复失败：" + err.Error())
			failure = err
		}
		if err := lease.Disable(); err != nil {
			c.core.Log("系统代理恢复失败：" + err.Error())
			failure = err
		}
		if failure == nil {
			c.core.Log("本次网络接管已清理，原网络设置已恢复")
		}
		c.core.Stop()
		c.publishIngress(session, NetworkView{}, failure)
	}()
	if err := lease.Recover(); err != nil {
		failure = err
		return
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, _, _ := c.core.SnapshotSince(0, nil)
		if status.Phase == kernel.Running {
			break
		}
		if status.Phase == kernel.Idle {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
	apply := func(kind string, on bool, settings model.Settings) (err error) {
		action := "关闭系统代理"
		if on {
			action = "启用系统代理"
		}
		if kind == "tun" {
			action = "关闭 TUN"
			if on {
				action = "启用 TUN"
			}
		}
		c.core.Log("开始" + action)
		defer func() {
			if err == nil {
				c.core.Log(action + "完成")
			} else if errors.Is(err, context.Canceled) {
				c.core.Log(action + "已取消")
			} else {
				c.core.Log(action + "失败：" + err.Error())
			}
		}()
		if kind == "system" {
			if on {
				return lease.Enable(settings.HTTPPort)
			}
			return lease.Disable()
		}
		if on {
			// Verify the working proxy before replacing the machine's default route.
			if current := session.node.Load(); current != nil {
				node = *current
			}
			check, cancel := context.WithTimeout(ctx, 12*time.Second)
			defer cancel()
			if err := probe.CheckConnectivity(check, settings.HTTPPort); err != nil {
				return fmt.Errorf("代理连通性未通过，未启用 TUN：%w", err)
			}
			return tun.Start(ctx, network.TUNOptions{Binary: filepath.Join(filepath.Dir(settings.KernelPath), "sing-box.exe"), KernelPath: settings.KernelPath, SOCKSPort: settings.SOCKSPort, DNS: settings.DNS, NodeServer: node.Server, NodePort: node.Port, NodePortRange: node.PortRange, RoutingMode: settings.RoutingMode, BypassChina: settings.BypassChina})
		}
		stop, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		return tun.Stop(stop)
	}
	if s.SystemProxy {
		if err := apply("system", true, s); err != nil {
			failure = err
			return
		}
		state.SystemProxy = true
	}
	if s.TUN {
		if err := apply("tun", true, s); err != nil {
			failure = err
			return
		}
		state.TUN = true
	}
	state.Busy = false
	c.core.Log("连接入口已就绪")
	c.publishIngress(session, state, nil)
	ticker.Reset(time.Second)
	repairAt := time.Now().Add(5 * time.Second)
	lastProxyError := ""
	for {
		select {
		case <-ctx.Done():
			return
		case command := <-session.commands:
			err := apply(command.kind, command.on, command.settings)
			committed := make(chan bool, 1)
			c.post(func() {
				if c.ingress != session {
					committed <- false
					return
				}
				if err != nil {
					c.core.Log("切换网络接管失败：" + err.Error())
					c.notice("切换失败，请查看日志", true)
					committed <- false
					return
				}
				next := c.state.Settings.Copy()
				if command.kind == "system" {
					next.SystemProxy = command.on
				} else {
					next.TUN = command.on
				}
				committed <- c.SaveSettings(next)
			})
			ok := false
			select {
			case ok = <-committed:
			case <-ctx.Done():
				return
			}
			if ok {
				s = command.settings
				if command.kind == "system" {
					state.SystemProxy = command.on
				} else {
					state.TUN = command.on
				}
			} else if err == nil {
				old := s.SystemProxy
				if command.kind == "tun" {
					old = s.TUN
				}
				if err := apply(command.kind, old, s); err != nil {
					failure = fmt.Errorf("撤销网络切换失败：%w", err)
					return
				}
			}
			state.Busy = false
			c.publishIngress(session, state, nil)
		case <-ticker.C:
			status, _, _ := c.core.SnapshotSince(0, nil)
			if status.Phase != kernel.Running {
				return
			}
			if state.TUN && !tun.Running() {
				failure = fmt.Errorf("TUN 桥接进程退出，已停止网络接管")
				return
			}
			if s.SystemProxy && !time.Now().Before(repairAt) {
				repairAt = time.Now().Add(5 * time.Second)
				effective, err := lease.State(s.HTTPPort)
				if err != nil {
					if lastProxyError != err.Error() {
						c.core.Log("无法核对系统代理：" + err.Error())
					}
					lastProxyError = err.Error()
					continue
				}
				if lastProxyError != "" {
					c.core.Log("系统代理状态核对已恢复")
					lastProxyError = ""
				}
				if !effective.Effective && session.repairProxy.Load() {
					if err := lease.Repair(s.HTTPPort); err != nil {
						if errors.Is(err, network.ErrProxyOwnershipChanged) {
							c.core.Log(err.Error())
							// Stop automatic repair for this session. Preserve
							// the local node and any still running TUN bridge.
							s.SystemProxy = false
							state.SystemProxy = false
							c.publishIngress(session, state, nil)
							continue
						}
						failure = err
						return
					}
					c.core.Log("已恢复系统代理接管")
					effective, err = lease.State(s.HTTPPort)
					if err != nil {
						failure = err
						return
					}
				}
				if state.SystemProxy != effective.Effective {
					state.SystemProxy = effective.Effective
					c.publishIngress(session, state, nil)
				}
			}
		}
	}
}

func (c *Controller) SetProxyMode(kind string, on bool) bool {
	if c.switching != nil {
		c.notice("正在切换节点，请稍候", false)
		return false
	}
	if c.maintenanceBlocked() {
		return false
	}
	if c.check {
		return false
	}
	if kind != "system" && kind != "tun" {
		return false
	}
	if on && kind == "tun" && !network.Elevated() {
		c.notice("启用 TUN 需要管理员权限", false)
		return false
	}
	if c.ingressBusy() {
		c.notice("正在切换网络，请稍候", false)
		return false
	}
	s := c.state.Settings.Copy()
	if kind == "system" {
		s.SystemProxy = on
	} else {
		s.TUN = on
	}
	if c.status.Phase == kernel.Idle {
		return c.SaveSettings(s)
	}
	if c.status.Phase != kernel.Running || c.ingress == nil {
		c.notice("连接正在变化，请稍候", false)
		return false
	}
	select {
	case c.ingress.commands <- ingressCommand{kind, on, s}:
		c.network.Busy = true
		c.invalidate()
		return true
	default:
		c.notice("正在切换网络，请稍候", false)
		return false
	}
}

func (c *Controller) SetRoutingMode(mode string) bool {
	if c.switching != nil {
		c.notice("正在切换节点，请稍候", false)
		return false
	}
	if c.maintenanceBlocked() {
		return false
	}
	if c.check {
		return false
	}
	if mode != "rule" && mode != "global" && mode != "direct" {
		return false
	}
	if c.ingressBusy() {
		c.notice("正在切换网络，请稍候", false)
		return false
	}
	s := c.state.Settings.Copy()
	s.RoutingMode = mode
	if c.status.Phase != kernel.Idle && c.status.Phase != kernel.Running {
		c.notice("请等待当前连接操作完成", false)
		return false
	}
	running := c.status.Phase == kernel.Running
	if running {
		return c.beginRoutingReload(s)
	}
	if !c.SaveSettings(s) {
		return false
	}
	return true
}

// CleanNetwork restores only Rain's recorded lease. It never resets another
// application's adapters, proxy preferences or unrelated routes.
func (c *Controller) CleanNetwork(ctx context.Context) error {
	if c.status.Phase != kernel.Idle || c.ingressBusy() {
		return fmt.Errorf("请先断开连接")
	}
	if err := network.NewProxyLease(c.dir, c.state.Settings.HTTPPort, c.state.Settings.SOCKSPort).RecoverOrphaned(); err != nil {
		return err
	}
	return c.RecoverTUN(ctx)
}

// RecoverTUN is also called from the maintenance worker after its UI gate.
func (c *Controller) RecoverTUN(ctx context.Context) error {
	return c.tun.Recover(ctx)
}

// Normal UI startup repairs abandoned ingress before allowing a connection.
// Read-only previews, tests and isolated renderers never call this entry.
func (c *Controller) RecoverNetworkOnStartup() {
	if c.check || c.loadError != nil || c.network.Busy || c.ingress != nil {
		return
	}
	s := c.state.Settings.Copy()
	c.network = NetworkView{Busy: true}
	c.networkJobs.Add(1)
	go func() {
		defer c.networkJobs.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := network.NewProxyLease(c.dir, s.HTTPPort, s.SOCKSPort).RecoverOrphaned()
		err = errors.Join(err, c.RecoverTUN(ctx))
		c.post(func() {
			c.network = NetworkView{}
			if err != nil {
				c.network.Error = err.Error()
				c.core.Log("启动网络恢复失败：" + err.Error())
				c.notice("网络恢复未完成，请查看日志", true)
			}
			c.invalidate()
		})
	}()
	c.invalidate()
}
