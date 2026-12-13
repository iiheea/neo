// Package client owns the independent Rain Go state and asynchronous operations.
// It has no window toolkit dependency. Views only change after input/core events.
package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"net/url"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/network"
	"rain/internal/platform"
	"rain/internal/probe"
	"rain/internal/store"
)

type delay struct {
	ms      int64
	failed  bool
	failure string
}
type Controller struct {
	dir                                    string
	state                                  model.State
	loadError                              error
	storeGuard                             *store.Guard
	ingress                                *ingressSession
	tun                                    *network.TUN
	ingressGeneration                      uint64
	network                                NetworkView
	maintenanceBusy                        bool
	core                                   *kernel.Manager
	memory                                 *memoryMonitor
	status                                 kernel.Status
	logs                                   []kernel.Log
	logVersion                             uint64
	telemetry                              kernel.Telemetry
	posted                                 chan func()
	closed                                 chan struct{}
	dirty                                  atomic.Bool
	presentationRevision                   atomic.Uint64
	check                                  bool
	delays                                 map[string]delay
	filterID                               string
	probeCancel, networkCancel             context.CancelFunc
	probeGeneration, probeDone, probeTotal int
	busy                                   bool
	busyID, modal, modalID, modalError     string
	name, source                           string
	noticeText                             string
	noticeError                            bool
	noticeUntil                            time.Time
	lastCoreError                          string
	request, revision, cacheRevision       uint64
	cacheFilter                            string
	visibleNodes                           []model.Node
	enabledNodeCount                       int
	exit                                   ExitView
	nodeExits                              nodeExitState
	nodeExitProbe                          func(context.Context, model.Node, model.Settings, string) (probe.Exit, error)
	exitCancel                             context.CancelFunc
	exitGeneration                         uint64
	exitProbe                              func(context.Context, int) (probe.Exit, error)
	probeJobs                              sync.WaitGroup
	networkJobs                            sync.WaitGroup
	subscriptionQueue                      []subscriptionJob
	nextPlanCheck                          time.Time
	activeRecord                           *model.SubscriptionRecord
	subscriptionAttempts                   map[string]time.Time
	subscriptionResults                    map[string]SubscriptionResult
	warpRegister                           func(context.Context, int) (model.Node, error)
	health                                 healthState
	switching                              *nodeSwitch
	switchProbe                            func(context.Context, model.Node, model.Settings, string) error
	switchIngressProbe                     func(context.Context, int) error
}
type SubscriptionResult struct {
	Generation uint64
	Message    string
	Failed     bool
	Until      time.Time
}

type View struct {
	SubscriptionResults                                            map[string]SubscriptionResult
	SessionNode                                                    model.Node
	State                                                          model.State
	Status                                                         kernel.Status
	Logs                                                           []kernel.Log
	LogVersion                                                     uint64
	Telemetry                                                      kernel.Telemetry
	Memory                                                         platform.MemorySample
	Nodes                                                          []model.Node
	EnabledNodeCount                                               int // Global usable catalog, independent of source/search filters.
	Filter, FilterName, Modal, ModalID, ModalError, Notice, BusyID string
	NoticeError, Busy, Probing                                     bool
	NoticeUntil                                                    time.Time
	ProbeDone, ProbeTotal                                          int
	Revision                                                       uint64
	PresentationRevision                                           uint64
	Network                                                        NetworkView
	Exit                                                           ExitView
	NodeExits                                                      map[string]NodeExitResult
	ExitChecking                                                   bool
	ExitDone, ExitTotal                                            int
	ActiveSubscriptionRecord                                       *model.SubscriptionRecord
}

func New(dir string, isolated bool) *Controller {
	return newController(dir, isolated, isolated)
}

// NewReadOnly loads the user's saved data while disabling telemetry and all
// network actions. It is used only for hidden startup/render stability checks.
func NewReadOnly(dir string) *Controller {
	return newController(dir, false, true)
}

func newController(dir string, resetState, disableOperations bool) *Controller {
	s, stateGuard, err := store.LoadGuarded(dir)
	if resetState {
		s, err = model.Default(), nil
	}
	if err == nil && s.Settings.KernelPath == "" {
		if exe, e := os.Executable(); e == nil {
			p := filepath.Join(filepath.Dir(exe), "runtime", "xray.exe")
			if f, e := os.Stat(p); e == nil && !f.IsDir() {
				s.Settings.KernelPath = p
			}
		}
	}
	c := &Controller{dir: dir, state: s, loadError: err, storeGuard: stateGuard, check: disableOperations, posted: make(chan func(), 128), closed: make(chan struct{}), delays: map[string]delay{}, exitProbe: probe.CheckExit, nodeExitProbe: probe.NodeExit}
	c.core = kernel.New(dir, func() { c.dirty.Store(true) })
	c.tun = network.NewTUN(dir, c.core.Log)
	if !disableOperations && err == nil {
		c.core.SetLogSecrets(s.SensitiveValues())
		if logErr := c.core.EnableLogPersistence(s.Settings.RetentionDays()); logErr != nil {
			c.core.Log("本地日志保存不可用，现有日志已保留")
		}
	}
	c.memory = newMemoryMonitor(c.closed, func() { c.dirty.Store(true) })
	if !disableOperations {
		c.core.EnableTelemetry(s.DailyUsage)
	}
	if err != nil {
		c.notice(err.Error(), true)
	}
	c.invalidate()
	return c
}
func (c *Controller) invalidate() { c.presentationRevision.Add(1); c.dirty.Store(true) }
func (c *Controller) post(f func()) {
	select {
	case c.posted <- f:
		c.invalidate()
	case <-c.closed:
	}
}
func (c *Controller) Poll() bool {
	if !c.dirty.Swap(false) {
		return false
	}
	for {
		select {
		case f := <-c.posted:
			f()
		default:
			goto done
		}
	}
done:
	previous := c.status
	c.status, c.logs, c.logVersion = c.core.SnapshotSince(c.logVersion, c.logs)
	if previous.Phase != kernel.Idle && c.status.Phase == kernel.Idle {
		next := c.state
		next.RepairSelection()
		if next.SelectedID != c.state.SelectedID {
			c.commit(next)
		}
	}
	c.telemetry = c.core.Telemetry()
	if !c.check {
		c.state.DailyUsage = c.telemetry.Days
	}
	c.syncExit(previous)
	if c.status.Error != "" && c.status.Error != c.lastCoreError {
		c.notice("连接失败，请查看日志", true)
		c.lastCoreError = c.status.Error
	}
	if c.status.Phase == kernel.Starting {
		c.lastCoreError = ""
	}
	return true
}
func (c *Controller) View() View {
	nodes := c.filteredNodes()
	return View{SubscriptionResults: c.subscriptionResults, SessionNode: c.runningNode(), State: c.state, Status: c.status, Logs: c.logs, LogVersion: c.logVersion, Telemetry: c.telemetry, Memory: c.memory.current(), PresentationRevision: c.presentationRevision.Load(), Network: c.network, Nodes: nodes, EnabledNodeCount: c.enabledNodeCount, Filter: c.filterID, FilterName: c.filterName(), Modal: c.modal, ModalID: c.modalID, ModalError: c.modalError, Notice: c.noticeText, NoticeError: c.noticeError, NoticeUntil: c.noticeUntil, Busy: c.busy, BusyID: c.busyID, Probing: c.probeCancel != nil, ProbeDone: c.probeDone, ProbeTotal: c.probeTotal, Revision: c.revision, Exit: c.exit, NodeExits: c.nodeExits.results, ExitChecking: c.nodeExits.cancel != nil, ExitDone: c.nodeExits.done, ExitTotal: c.nodeExits.total, ActiveSubscriptionRecord: c.activeRecord}
}

func (c *Controller) runningNode() model.Node {
	if c.status.Phase != kernel.Idle && c.ingress != nil {
		if n := c.ingress.node.Load(); n != nil && n.ID == c.status.NodeID {
			return *n
		}
	}
	return model.Node{}
}

// A catalog refresh can remove/replace the connected node. That must neither
// change the running session nor make its card claim another node is in use.
func (v View) ConnectionNode() (model.Node, bool) {
	if v.Status.Phase != kernel.Idle {
		if v.SessionNode.ID != "" && v.SessionNode.ID == v.Status.NodeID {
			return v.SessionNode, true
		}
		for _, n := range v.State.Nodes {
			if n.ID == v.Status.NodeID {
				return n, true
			}
		}
	}
	return v.State.Selected()
}

// LoadError lets the window reject a failed account load instead of presenting
// the default empty state as though the user's nodes had disappeared.
func (c *Controller) LoadError() error { return c.loadError }

func (c *Controller) LoadedFingerprint() (bool, string) { return c.storeGuard.Fingerprint() }
func (c *Controller) VerifyLoadedState() error {
	if c.loadError != nil {
		return c.loadError
	}
	return c.storeGuard.Validate()
}
func (c *Controller) Connect() {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会启动代理", false)
		return
	}
	c.toggleConnect()
	c.invalidate()
}
func (c *Controller) Probe() {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会发起测速", false)
		return
	}
	c.startProbe()
	c.invalidate()
}

func (c *Controller) ProbeNode(id string) {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会发起测速", false)
		return
	}
	if c.probeCancel != nil {
		c.notice("请先停止当前测速", false)
		return
	}
	for _, n := range c.state.Nodes {
		if n.ID == id {
			if !c.state.NodeEnabled(n) {
				c.notice("请先启用这个节点所属的订阅", false)
				return
			}
			c.startProbeNodes([]model.Node{n})
			c.invalidate()
			return
		}
	}
}

// Resolve keys back against the current source, never accept stale/copied
// node objects from the view or reach across a newly selected source.
func (c *Controller) ProbeVisible(ids []string) {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会发起测速", false)
		return
	}
	if c.probeCancel != nil {
		c.startProbe()
		c.invalidate()
		return
	}
	wanted := make(map[string]bool, len(ids))
	for _, id := range ids {
		wanted[id] = true
	}
	var nodes []model.Node
	for _, n := range c.filteredNodes() {
		if wanted[n.ID] && c.state.NodeEnabled(n) {
			nodes = append(nodes, n)
		}
	}
	c.startProbeNodes(nodes)
	c.invalidate()
}

func (c *Controller) ConnectNode(id string) {
	if c.check {
		c.notice("画面预览不会启动代理", false)
		return
	}
	if c.status.Phase == kernel.Running {
		c.Select(id)
		return
	}
	if c.status.Phase != kernel.Idle {
		c.notice("请先断开当前连接", false)
		return
	}
	c.Select(id)
	if c.state.SelectedID == id {
		c.Connect()
	}
}
func (c *Controller) Filter(id string) {
	if c.filterID != id && c.probeCancel != nil {
		c.startProbe()
	}
	if c.filterID != id {
		c.visibleNodes = nil
	}
	c.filterID = id
	c.invalidate()
}
func (c *Controller) Select(id string) {
	if c.switching != nil {
		c.notice("正在切换节点，请稍候", false)
		return
	}
	if c.status.Phase == kernel.Running {
		c.beginNodeSwitch(id)
		return
	}
	if c.status.Phase != kernel.Idle {
		c.notice("切换节点前请先断开当前连接", false)
		return
	}
	if id == c.state.SelectedID {
		c.stopHealth()
		c.health.wantConnected = false
		return
	}
	found := false
	for _, n := range c.state.Nodes {
		if n.ID == id {
			found = true
			if !c.state.NodeEnabled(n) {
				c.notice("请先启用这个节点所属的订阅", false)
				return
			}
			break
		}
	}
	if !found {
		c.notice("这个节点已不存在", true)
		return
	}
	s := c.state
	s.SelectedID = id
	if c.commit(s) {
		// A manual choice outranks an automatic backup already queued while
		// the previous session was stopping. Old health results are stale.
		c.stopHealth()
		c.health.wantConnected = false
	}
	c.invalidate()
}
func (c *Controller) Open(mode, id string) {
	c.modal, c.modalID, c.modalError = mode, id, ""
	c.invalidate()
}
func (c *Controller) CloseModal() {
	if c.busy && (c.busyID == "import" || c.busyID == "warp") {
		c.cancelNetwork()
	}
	c.modal = ""
	c.invalidate()
}
func (c *Controller) Import(mode, name, source string) {
	if c.maintenanceBlocked() {
		return
	}
	if c.check && mode == "subscription" {
		c.notice("画面预览不会访问订阅", false)
		return
	}
	c.modal, c.name, c.source = mode, name, source
	c.submitImport()
	c.invalidate()
}
func (c *Controller) Delete() {
	switch c.modal {
	case "deleteNode":
		c.deleteNode(c.modalID)
	case "deleteSubscription":
		c.deleteSubscription(c.modalID)
	}
	c.invalidate()
}
func (c *Controller) Update(id string) {
	if c.maintenanceBlocked() {
		return
	}
	if c.check {
		c.notice("画面预览不会访问订阅", false)
		return
	}
	for _, s := range c.state.Subscriptions {
		if s.ID == id {
			c.updateSubscription(s)
			c.invalidate()
			return
		}
	}
}
func (c *Controller) ClearLogs() { c.core.ClearLogs() }
func (c *Controller) EditSubscription(id, name, address string) {
	if c.busy && c.busyID == id {
		c.modalError = "请等待这个订阅更新完成再编辑"
		c.invalidate()
		return
	}
	name, address = strings.TrimSpace(name), strings.TrimSpace(address)
	parsed, err := url.Parse(address)
	if name == "" || len([]rune(name)) > 80 {
		c.modalError = "名称须为 1–80 个字"
		c.invalidate()
		return
	}
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil {
		c.modalError = "请填写有效的 HTTP 或 HTTPS 订阅地址"
		c.invalidate()
		return
	}
	next := c.state
	next.Subscriptions = append([]model.Subscription(nil), next.Subscriptions...)
	for i, s := range next.Subscriptions {
		if s.ID == id {
			next.Subscriptions[i].Name = name
			next.Subscriptions[i].URL = address
			if s.URL != address {
				next.Subscriptions[i].Quota = model.SubscriptionQuota{}
				next.Subscriptions[i].UpdatedAt = time.Time{}
				next.Subscriptions[i].AttemptedAt = time.Time{}
			}
			if c.commit(next) {
				c.modal = ""
				c.notice("订阅已保存", false)
			}
			return
		}
	}
}

// PreviewState is only available in explicitly isolated visual checks. It never
// writes a state file and cannot change a normally running client's account.
func (c *Controller) PreviewState(s model.State) error {
	if !c.check {
		return fmt.Errorf("预览状态只能用于隔离自检")
	}
	for i := range s.Nodes {
		if err := s.Nodes[i].Normalize(); err != nil {
			return err
		}
	}
	s.RepairSelection()
	c.state = s
	c.revision++
	c.visibleNodes = nil
	c.invalidate()
	return nil
}
func (c *Controller) Delay(id string) (int64, bool, bool) {
	d, ok := c.delays[id]
	return d.ms, d.failed, ok
}
func (c *Controller) DelayFailure(id string) string {
	if d, ok := c.delays[id]; ok && d.failed {
		if d.failure != "" {
			return d.failure
		}
		return "失败"
	}
	return ""
}
func (c *Controller) SaveSettings(s model.Settings) bool {
	if c.status.Phase != kernel.Idle && (s.KernelPath != c.state.Settings.KernelPath || s.SOCKSPort != c.state.Settings.SOCKSPort || s.HTTPPort != c.state.Settings.HTTPPort) {
		c.notice("请先断开连接再修改内核和端口", true)
		return false
	}
	if err := c.validateSettingsChange(s); err != nil {
		c.notice(err.Error(), true)
		return false
	}
	previous := c.state.Settings.Copy()
	startupChanged := previous.AutoStart != s.AutoStart && !c.check
	if startupChanged {
		if err := platform.SetAutoStart(s.AutoStart); err != nil {
			c.notice("开机启动修改失败："+err.Error(), true)
			return false
		}
	}
	next := c.state
	next.Settings = s.Copy()
	probeModeChanged := next.Settings.TCPOnly != c.state.Settings.TCPOnly
	ok := c.commit(next)
	if !ok && startupChanged {
		if err := platform.SetAutoStart(previous.AutoStart); err != nil {
			c.core.Log("开机启动回滚失败：" + err.Error())
		}
	}
	if ok {
		c.updateIngressPreferences(s)
		c.settingsApplied(previous)
		c.nextPlanCheck = time.Time{}
		if !s.AutoUpdate {
			jobs := c.subscriptionQueue[:0]
			for _, job := range c.subscriptionQueue {
				if job.trigger != "定时更新" {
					jobs = append(jobs, job)
				}
			}
			c.subscriptionQueue = jobs
		}
		if probeModeChanged {
			c.stopProbe("测速方式已更改")
			clear(c.delays)
			c.probeDone, c.probeTotal = 0, 0
		}
		c.notice("设置已保存", false)
	}
	return ok
}
func (c *Controller) Notice(s string, bad bool) { c.notice(s, bad) }
func (c *Controller) LogDetail(s string)        { c.core.Log(s) }
func (c *Controller) notice(s string, bad bool) {
	if bad {
		c.core.Log(s)
		if len([]rune(s)) > 40 || strings.ContainsAny(s, "\r\n") {
			s = "操作失败，请查看日志"
		}
	}
	c.noticeText, c.noticeError, c.noticeUntil = s, bad, time.Now().Add(7*time.Second)
	c.invalidate()
}
func (c *Controller) Close() {
	c.cancelNodeSwitch()
	c.cancelIngress()
	c.cancelNodeExits()
	c.stopHealth()
	close(c.closed)
	<-c.memory.done
	if c.exitCancel != nil {
		c.exitCancel()
	}
	if c.probeCancel != nil {
		c.stopProbe("软件退出")
	}
	if c.networkCancel != nil {
		c.cancelNetwork()
	}
	c.waitIngressCleanup()
	c.core.Stop()
	c.probeJobs.Wait()
	c.networkJobs.Wait()
	// Stop all producers before the final disk drain.
	c.core.Close()
}
func (c *Controller) commit(next model.State) bool {
	if c.loadError != nil {
		c.notice("配置读取失败，原文件已保留，请使用新的数据目录", true)
		return false
	}
	if !c.check {
		if err := c.storeGuard.Save(next); err != nil {
			c.notice("保存失败："+err.Error(), true)
			return false
		}
	}
	c.state = next
	c.pruneNodeExits(next)
	if !c.check {
		c.core.SetLogSecrets(next.SensitiveValues())
	}
	c.revision++
	c.visibleNodes = nil
	// No delay results means there is nothing to prune or index.
	if len(c.delays) != 0 {
		live := make(map[string]bool, len(next.Nodes))
		for _, n := range next.Nodes {
			live[n.ID] = true
		}
		for id := range c.delays {
			if !live[id] {
				delete(c.delays, id)
			}
		}
	}
	c.invalidate()
	return true
}
func (c *Controller) filteredNodes() []model.Node {
	if c.cacheRevision == c.revision && c.cacheFilter == c.filterID && c.visibleNodes != nil {
		return c.visibleNodes
	}
	// The saved catalog also owns disabled subscription nodes so re-enabling
	// never needs a download. Publish only usable sources, as the original
	// AppState._subNodes does; every source filter shares this same rule.
	matches := func(n *model.Node) bool {
		return c.filterID == "" || n.SubscriptionID == c.filterID || c.filterID == "manual" && n.SubscriptionID == ""
	}
	// A filtered view owns only its matches, never the capacity of every source.
	// Published views are immutable: discard references, never clear old arrays.
	count, enabled := 0, 0
	for i := range c.state.Nodes {
		n := &c.state.Nodes[i]
		if !c.state.NodeEnabled(*n) {
			continue
		}
		enabled++
		if matches(n) {
			count++
		}
	}
	nodes := c.state.Nodes
	if count == 0 || count != len(nodes) {
		nodes = make([]model.Node, 0, count)
		for i := range c.state.Nodes {
			n := &c.state.Nodes[i]
			if matches(n) && c.state.NodeEnabled(*n) {
				nodes = append(nodes, *n)
			}
		}
	}
	c.cacheRevision, c.cacheFilter, c.visibleNodes = c.revision, c.filterID, nodes
	c.enabledNodeCount = enabled
	return nodes
}
func (c *Controller) filterName() string {
	if c.filterID == "manual" {
		return "手动节点"
	}
	for _, s := range c.state.Subscriptions {
		if s.ID == c.filterID {
			return s.Name
		}
	}
	return "全部订阅"
}
func (c *Controller) openImport(mode string) {
	c.modal, c.modalError, c.name, c.source = mode, "", "", ""
}
func (c *Controller) toggleConnect() {
	c.cancelNodeSwitch()
	if c.status.Phase != kernel.Idle {
		c.core.Log("开始断开连接并恢复网络")
		c.stopHealth()
		c.health.wantConnected = false
		if c.exitCancel != nil {
			c.exitCancel()
			c.exitCancel = nil
		}
		c.exitGeneration++
		c.exit = ExitView{}
		c.stopCoreAfterIngress()
		return
	}
	n, ok := c.state.Selected()
	if !ok {
		c.openImport("nodes")
		return
	}
	if !c.state.NodeEnabled(n) {
		c.notice("请先启用这个节点所属的订阅", false)
		return
	}
	if n.SubscriptionID != "" && c.busy && c.busyID == n.SubscriptionID {
		c.notice("请等待这个订阅更新完成再连接", false)
		return
	}
	if strings.TrimSpace(c.state.Settings.KernelPath) == "" {
		c.notice("请先在设置中选择 Xray 内核", false)
		return
	}
	c.health.wantConnected = true
	c.health.restarts = 0
	c.health.attempted = nil
	if err := c.startCore(n); err != nil {
		c.health.wantConnected = false
		c.notice(err.Error(), true)
	}
}
func (c *Controller) startProbe() {
	if c.probeCancel != nil {
		c.stopProbe("用户停止或切换节点分组")
		c.notice("已停止测速", false)
		return
	}
	nodes := append([]model.Node(nil), c.filteredNodes()...)
	active := nodes[:0]
	for _, n := range nodes {
		if c.state.NodeEnabled(n) {
			active = append(active, n)
		}
	}
	nodes = active
	c.startProbeNodes(nodes)
}

func (c *Controller) stopProbe(reason string) {
	if c.probeCancel == nil {
		return
	}
	c.probeCancel()
	c.probeCancel = nil
	c.probeGeneration++
	c.core.Log(fmt.Sprintf("测速已取消（%d / %d 已完成）：%s", c.probeDone, c.probeTotal, reason))
}

func (c *Controller) startProbeNodes(nodes []model.Node) {
	if c.nodeExitCleaning() {
		c.notice("请先停止出口检测", false)
		return
	}
	if len(nodes) == 0 {
		c.notice("当前分组没有节点", false)
		return
	}
	settings := c.state.Settings
	if !settings.TCPOnly && strings.TrimSpace(settings.KernelPath) == "" {
		c.notice("请先选择 Xray 内核，真连测速需要通过实际代理请求验证", true)
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.probeCancel = cancel
	c.probeGeneration++
	generation := c.probeGeneration
	c.probeDone, c.probeTotal = 0, len(nodes)
	mode := "真连测速"
	if settings.TCPOnly {
		mode = "TCP 测速"
	}
	c.core.Log(fmt.Sprintf("开始%s · %d 个节点", mode, len(nodes)))
	names := make(map[string]string, len(nodes))
	for _, n := range nodes {
		names[n.ID] = n.Name
	}
	failed := 0 // Only read/written by callbacks on the controller owner.
	c.probeJobs.Add(1)
	go func() {
		defer c.probeJobs.Done()
		deliver := func(r probe.Result) {
			c.post(func() {
				if generation != c.probeGeneration {
					return
				}
				failure := ""
				if r.Err != nil {
					failed++
					c.core.Log("节点测速失败（" + names[r.ID] + "）：" + r.Err.Error())
					failure = "失败"
					var timeout net.Error
					if errors.Is(r.Err, context.DeadlineExceeded) || errors.As(r.Err, &timeout) && timeout.Timeout() {
						failure = "超时"
					}
				}
				c.delays[r.ID] = delay{ms: max(1, r.Delay.Milliseconds()), failed: r.Err != nil, failure: failure}
				c.probeDone++
			})
		}
		if settings.TCPOnly {
			probe.TCP(ctx, nodes, deliver)
		} else {
			probe.Real(ctx, nodes, settings, c.dir, deliver)
		}
		c.post(func() {
			if generation != c.probeGeneration {
				return
			}
			cancel()
			c.probeCancel = nil
			c.core.Log(fmt.Sprintf("%s完成 · %d 个节点，成功 %d，失败 %d", mode, c.probeDone, c.probeDone-failed, failed))
			c.notice(fmt.Sprintf("%s完成 · %d 个节点", mode, c.probeDone), false)
		})
	}()
}
func (c *Controller) deleteNode(id string) {
	if c.status.Phase != kernel.Idle && c.status.NodeID == id {
		c.modalError = "请先断开正在使用的节点"
		return
	}
	next := c.state
	next.Nodes = nil
	for _, n := range c.state.Nodes {
		if n.ID != id {
			next.Nodes = append(next.Nodes, n)
		}
	}
	next.RepairSelection()
	if c.commit(next) {
		c.modal = ""
		c.notice("节点已删除", false)
		c.core.Log("手动节点已删除")
	}
}
