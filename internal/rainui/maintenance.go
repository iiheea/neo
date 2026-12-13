package rainui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/maintenance"
	"rain/internal/model"
	"rain/internal/network"
	"rain/internal/platform"
)

type maintenanceEvent struct {
	id, phase, message, kind, version string
	sequence                          uint64
	log                               string
	err                               error
	update                            *maintenance.Update
	gate                              chan error
	newKernelPath                     string
	restart                           bool
	recovery                          bool
}

type maintenanceUI struct {
	ctx                         context.Context
	cancel                      context.CancelFunc
	jobs                        sync.WaitGroup
	events                      chan maintenanceEvent
	updates                     map[string]maintenance.Update
	versions                    map[string]string
	scanStarted, active, locked bool
	recoveryStarted             bool
	sequence                    uint64
	activeID                    string
	jobCancel                   context.CancelFunc
	pauseRequested              bool
	newUpdater                  func(int) *maintenance.Updater
}

func (g *Game) ensureMaintenance() *maintenanceUI {
	if g.maintenance == nil {
		ctx, cancel := context.WithCancel(context.Background())
		g.maintenance = &maintenanceUI{ctx: ctx, cancel: cancel, events: make(chan maintenanceEvent, 128), updates: map[string]maintenance.Update{}, versions: map[string]string{}}
	}
	return g.maintenance
}

func (g *Game) closeMaintenance() {
	if g.maintenance != nil {
		g.maintenance.cancel()
		g.maintenance.jobs.Wait()
		terminal := false
		for {
			select {
			case event := <-g.maintenance.events:
				if event.log != "" {
					g.maintenanceLog(event.log)
				} else if event.id == g.maintenance.activeID && event.sequence == g.maintenance.sequence && event.gate == nil && event.phase != "progress" {
					terminal = true
					if event.err != nil {
						g.maintenanceLog(maintenanceActionLabel(event.id) + "结束：" + event.err.Error())
					} else {
						g.maintenanceLog(maintenanceActionLabel(event.id) + "：" + event.message)
					}
				}
			default:
				goto drained
			}
		}
	drained:
		if g.maintenance.active && !terminal {
			g.maintenanceLog("软件退出，维护任务已停止但未收到最终确认结果（" + g.maintenance.activeID + "）")
		}
		if g.maintenance.locked && g.controller != nil {
			g.controller.SetMaintenanceBusy(false)
			g.maintenance.locked = false
		}
	}
}

func (g *Game) kernelVersionLabel(kind, fallback string) string {
	if g.maintenance != nil {
		if v := g.maintenance.versions[kind]; v != "" {
			return v
		}
	}
	return fallback
}

func maintenanceExecutable(kind, kernelPath, installDir string) string {
	if kind == "xray" && kernelPath != "" {
		return kernelPath
	}
	name := map[string]string{"xray": "xray.exe", "sing": "sing-box.exe", "mihomo": "mihomo.exe"}[kind]
	return filepath.Join(installDir, "runtime", name)
}

func (g *Game) pollMaintenance() {
	if g.controller == nil || g.options.Preview || g.options.Check || g.options.Measure || g.options.StartupCheck || g.options.StabilityCheck {
		return
	}
	m := g.ensureMaintenance()
	if !m.recoveryStarted {
		m.recoveryStarted = true
		dataDir := g.dir
		m.jobs.Add(1)
		go func() {
			defer m.jobs.Done()
			r, found, err := maintenance.ConsumeAppUpdateResult(m.ctx, dataDir)
			if !found && err == nil {
				return
			}
			event := maintenanceEvent{id: "app-update", phase: "done", message: "软件已更新", recovery: true}
			if err != nil {
				event.err = err
			} else if !r.Success {
				event.err = errors.New(r.Message)
			}
			select {
			case m.events <- event:
			case <-m.ctx.Done():
			}
		}()
	}
	if !m.scanStarted && (g.page == 4 || g.view.Modal == "kernel") {
		m.scanStarted = true
		self, e := os.Executable()
		if e == nil {
			paths := map[string]string{}
			for _, kind := range []string{"xray", "sing", "mihomo"} {
				paths[kind] = maintenanceExecutable(kind, g.view.State.Settings.KernelPath, filepath.Dir(self))
			}
			m.jobs.Add(1)
			go func() {
				defer m.jobs.Done()
				for _, kind := range []string{"xray", "sing", "mihomo"} {
					v, e := maintenance.BinaryVersion(m.ctx, kind, paths[kind])
					if errors.Is(e, os.ErrNotExist) {
						v = "未安装"
					} else if e != nil {
						v = "版本读取失败"
					}
					select {
					case m.events <- maintenanceEvent{kind: kind, version: v}:
					case <-m.ctx.Done():
						return
					}
				}
			}()
		}
	}
	for {
		select {
		case event := <-m.events:
			if event.recovery {
				if event.err != nil {
					g.controller.LogDetail("上次软件更新：" + event.err.Error())
				} else {
					g.controller.LogDetail("软件更新完成，临时文件已清理")
				}
				if !m.active {
					if event.err != nil {
						g.finishOperation(event.id, "error", "上次更新未完成，请查看日志")
					} else {
						g.finishOperation(event.id, "done", event.message)
					}
				}
				continue
			}
			g.applyMaintenanceEvent(event)
		default:
			return
		}
	}
}

func (g *Game) maintenanceLog(message string) {
	if g.controller != nil {
		g.controller.LogDetail(message)
	}
}

// Only the owner thread changes UI state or the installation lock. A previous
// request can never unlock, finish or move the progress of a newer request.
func (g *Game) applyMaintenanceEvent(event maintenanceEvent) {
	m := g.ensureMaintenance()
	if event.id != "" && (!m.active || event.sequence != m.sequence || event.id != m.activeID) {
		if event.gate != nil {
			event.gate <- context.Canceled
		}
		return
	}
	if event.kind != "" && event.version != "" && (event.id != "" || m.versions[event.kind] == "") {
		m.versions[event.kind] = event.version
		g.dirty = true
	}
	if event.log != "" {
		g.maintenanceLog(event.log)
		return
	}
	if event.gate != nil {
		var gateErr error
		if m.pauseRequested {
			gateErr = context.Canceled
		}
		if event.phase == "stage" {
			if gateErr == nil {
				s := g.operation(event.id)
				s.installing, s.hasPercent = true, false
				s.message = "解压并校验…"
				g.dirty = true
			}
		} else {
			if gateErr == nil {
				if g.controller == nil {
					gateErr = errors.New("当前会话不可用")
				} else {
					gateErr = g.controller.BeginMaintenance(event.kind)
					m.locked = gateErr == nil
				}
			}
		}
		event.gate <- gateErr
		return
	}
	if event.phase == "progress" {
		if !m.pauseRequested {
			g.operationProgress(event.id, event.message)
		}
		return
	}
	if event.id == "" {
		return
	}
	pausing := m.pauseRequested
	m.active, m.pauseRequested, m.activeID = false, false, ""
	if m.jobCancel != nil {
		m.jobCancel()
		m.jobCancel = nil
	}
	if m.locked {
		if g.controller != nil {
			g.controller.SetMaintenanceBusy(false)
		}
		m.locked = false
	}
	if event.update != nil {
		m.updates[event.id] = *event.update
	} else if event.phase == "latest" {
		delete(m.updates, event.id)
	}
	s := g.operation(event.id)
	s.resume = false
	if event.err != nil {
		var downloadErr *maintenance.DownloadError
		if errors.As(event.err, &downloadErr) && downloadErr.Total > 0 {
			s.hasPercent = true
			s.percent = int(downloadErr.Downloaded * 100 / downloadErr.Total)
		}
		if pausing && errors.Is(event.err, context.Canceled) && !s.installing {
			s.resume = true
			g.finishOperation(event.id, "paused", "已暂停")
			g.maintenanceLog("更新下载已暂停（" + event.id + "），已下载内容保留")
		} else {
			s.resume = downloadErr != nil && downloadErr.Resumable
			g.maintenanceLog("维护操作失败（" + event.id + "）：" + event.err.Error())
			message := "操作失败，请查看日志"
			if s.resume {
				message = "下载中断，可继续；详情见日志"
			}
			g.finishOperation(event.id, "error", message)
		}
	} else {
		g.maintenanceLog(maintenanceActionLabel(event.id) + "：" + event.message)
		g.finishOperation(event.id, event.phase, event.message)
	}
	if event.newKernelPath != "" && g.controller != nil {
		settings := g.view.State.Settings.Copy()
		settings.KernelPath = event.newKernelPath
		if !g.controller.SaveSettings(settings) {
			g.finishOperation(event.id, "error", "内核已安装，路径保存失败，请查看日志")
		}
	}
	if event.restart {
		g.quit = true
	}
}

func (g *Game) pauseMaintenance(id string) {
	m := g.maintenance
	s := g.operation(id)
	if m == nil || !m.active || m.activeID != id || m.pauseRequested || m.jobCancel == nil || s.phase != "downloading" || s.installing {
		return
	}
	m.pauseRequested = true
	s.phase, s.message = "pausing", ""
	g.dirty = true
	m.jobCancel()
}

func (g *Game) startMaintenance(id string, install bool) {
	if g.controller == nil || g.options.Measure || g.options.StartupCheck || g.options.StabilityCheck {
		g.finishOperation(id, "error", "当前检查模式不执行维护操作")
		return
	}
	m := g.ensureMaintenance()
	if m.active {
		g.finishOperation(id, "error", "请等待当前操作完成")
		return
	}
	self, err := os.Executable()
	if err != nil {
		g.maintenanceLog(maintenanceActionLabel(id) + "失败，无法读取程序位置：" + err.Error())
		g.finishOperation(id, "error", "无法读取程序位置")
		return
	}
	// State.Copy is a serialized snapshot: slices, maps and credential strings
	// are owned by this operation. No worker touches a live controller or UI.
	bytes, err := json.Marshal(g.view.State)
	if err != nil {
		g.maintenanceLog(maintenanceActionLabel(id) + "失败，无法建立配置快照：" + err.Error())
		g.finishOperation(id, "error", "配置快照失败")
		return
	}
	var state model.State
	if err := json.Unmarshal(bytes, &state); err != nil {
		g.maintenanceLog(maintenanceActionLabel(id) + "失败，无法读取配置快照：" + err.Error())
		g.finishOperation(id, "error", "配置快照失败")
		return
	}
	installDir, dataDir := filepath.Dir(self), g.dir
	controller := g.controller
	var exportPath string
	if id == "export-cfg" || id == "export-diag" {
		name := "Rain-config.json"
		if id == "export-diag" {
			name = "Rain-diagnostic.json"
		}
		exportPath, err = platform.SaveFile(0, name, "JSON (*.json)\x00*.json\x00\x00")
		if err != nil {
			g.controller.LogDetail("导出路径选择失败：" + err.Error())
			g.finishOperation(id, "error", "无法选择导出位置")
			return
		}
		if exportPath == "" {
			g.maintenanceLog(maintenanceActionLabel(id) + "已取消")
			g.finishOperation(id, "idle", "")
			return
		}
	}
	proxyPort := 0
	if g.view.Status.Phase == kernel.Running {
		proxyPort = state.Settings.HTTPPort
	}
	diag := maintenance.Diagnostic{Nodes: len(state.Nodes), Subscriptions: len(state.Subscriptions), Protocols: map[string]int{}, Connected: g.view.Status.Phase == kernel.Running, Logs: len(g.view.Logs), KernelVersions: map[string]string{}}
	for _, n := range state.Nodes {
		diag.Protocols[n.Protocol]++
	}
	for k, v := range m.versions {
		diag.KernelVersions[k] = v
	}
	diag.PrivateWorkingSet = g.view.Memory.Host.Bytes
	update, hasUpdate := m.updates[id]
	newUpdater := m.newUpdater
	if newUpdater == nil {
		newUpdater = maintenance.New
	}
	m.active = true
	m.sequence++
	sequence := m.sequence
	m.activeID, m.pauseRequested = id, false
	verb := "开始："
	if id == "app-update" || strings.HasPrefix(id, "up-") {
		verb = "开始检查："
	}
	if install {
		verb = "开始下载并安装（可用缓存会复用）："
	}
	g.maintenanceLog(verb + maintenanceActionLabel(id))
	jobContext, jobCancel := context.WithCancel(m.ctx)
	m.jobCancel = jobCancel
	m.jobs.Add(1)
	go func() {
		defer m.jobs.Done()
		defer jobCancel()
		ctx := jobContext
		if !install {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
		}
		progress := func(message string) {
			select {
			case m.events <- maintenanceEvent{id: id, sequence: sequence, phase: "progress", message: message}:
			default:
			}
		}
		gate := func(phase, kind string) error {
			ch := make(chan error, 1)
			select {
			case m.events <- maintenanceEvent{id: id, sequence: sequence, phase: phase, kind: kind, gate: ch}:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case err := <-ch:
				return err
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		result := maintenanceEvent{id: id, sequence: sequence, phase: "done", message: "已完成"}
		run := func() error {
			switch id {
			case "export-cfg":
				return maintenance.ExportConfig(ctx, exportPath, state)
			case "export-diag":
				return maintenance.ExportDiagnostic(ctx, exportPath, diag)
			case "clean-tun":
				if err := gate("", "clean-tun"); err != nil {
					return err
				}
				return controller.RecoverTUN(ctx)
			}
			kind := map[string]string{"app-update": "app", "up-xray": "xray", "up-sing": "sing", "up-mihomo": "mihomo"}[id]
			if kind == "" {
				return errors.New("未知维护操作")
			}
			u := newUpdater(proxyPort)
			defer u.Close()
			u.Log = func(message string) {
				select {
				case m.events <- maintenanceEvent{id: id, sequence: sequence, log: message}:
				case <-ctx.Done():
				}
			}
			executable := maintenanceExecutable(kind, state.Settings.KernelPath, installDir)
			if !install {
				checked, err := u.Check(ctx, kind, executable)
				if errors.Is(err, maintenance.ErrNoCompatibleRelease) {
					result.phase, result.message = "latest", err.Error()
					return nil
				}
				if err != nil {
					return err
				}
				result.update = &checked
				result.kind = kind
				result.version = checked.CurrentVersion
				if checked.New {
					result.phase = "available"
					result.message = "发现新版本 " + checked.Version
				} else {
					result.phase = "latest"
					result.message = "已是最新版本 " + checked.CurrentVersion
				}
				return nil
			}
			if !hasUpdate || !update.New {
				return errors.New("请先重新检查更新")
			}
			work := filepath.Join(dataDir, "maintenance")
			if err := os.MkdirAll(work, 0700); err != nil {
				return err
			}
			archive, err := u.Download(ctx, update, work, progress)
			if err != nil {
				return err
			}
			if err := gate("stage", kind); err != nil {
				// Pause can arrive just as the last body read completes. The fully
				// verified cache is reusable too; do not throw it away in this race.
				return err
			}
			keepArchive := false
			defer func() {
				if !keepArchive {
					os.Remove(archive)
				}
			}()
			// Download duration is governed by activity, not a short total timer.
			// Extraction and installation still have a finite overall budget.
			var installCancel context.CancelFunc
			ctx, installCancel = context.WithTimeout(ctx, 5*time.Minute)
			defer installCancel()
			progress("解压并校验…")
			stage, err := maintenance.Extract(ctx, update, archive, work)
			if err != nil {
				return err
			}
			keepStage := false
			defer func() {
				if !keepStage {
					os.RemoveAll(stage.Dir)
				}
			}()
			if kind == "xray" && len(state.Nodes) > 0 {
				var selected model.Node
				for _, n := range state.Nodes {
					if n.ID == state.SelectedID {
						selected = n
						break
					}
				}
				if selected.ID != "" {
					cfg, err := kernel.Config(selected, state.Settings)
					if err != nil {
						return err
					}
					if err = maintenance.CheckConfig(ctx, kind, filepath.Join(stage.Dir, "xray.exe"), cfg); err != nil {
						return err
					}
				}
			}
			if kind == "sing" {
				cfg, err := network.TUNConfig(network.TUNOptions{Binary: executable, KernelPath: maintenanceExecutable("xray", state.Settings.KernelPath, installDir), SOCKSPort: state.Settings.SOCKSPort, DNS: state.Settings.DNSServer()})
				if err != nil {
					return err
				}
				if err = maintenance.CheckConfig(ctx, kind, filepath.Join(stage.Dir, "sing-box.exe"), cfg); err != nil {
					return err
				}
			}
			if err = gate("", kind); err != nil {
				var blocked *client.MaintenanceBlockedError
				if errors.As(err, &blocked) {
					// A verified ZIP remains in the existing size/count/age-bounded
					// download cache. A later click revalidates and reuses it.
					keepArchive = true
					result.phase, result.message = "ready", "已下载；"+blocked.Reason+"后安装"
					u.Log("更新包已下载并校验（" + id + "），暂缓安装：" + blocked.Reason)
					return nil
				}
				return err
			}
			progress("安装并校验…")
			backupRoot := filepath.Join(dataDir, "backups", "updates")
			if kind == "app" {
				if err = maintenance.StartAppUpdate(stage, installDir, backupRoot, dataDir); err != nil {
					return err
				}
				keepStage = true
				result.restart = true
				result.message = "正在重启安装更新"
				return nil
			}
			for i := range stage.Files {
				if strings.EqualFold(filepath.Ext(stage.Files[i].Relative), ".exe") {
					stage.Files[i].Relative = filepath.Base(executable)
				}
			}
			if err = maintenance.Install(ctx, stage, filepath.Dir(executable), backupRoot, func() error {
				v, err := maintenance.BinaryVersion(ctx, kind, executable)
				if err != nil {
					return err
				}
				if v != update.Version {
					return errors.New("安装后的内核版本不符")
				}
				return nil
			}); err != nil {
				return err
			}
			result.kind, result.version = kind, update.Version
			result.message = fmt.Sprintf("已更新至 %s", update.Version)
			if kind == "xray" && state.Settings.KernelPath == "" {
				result.newKernelPath = executable
			}
			return nil
		}
		result.err = run()
		select {
		case m.events <- result:
		case <-m.ctx.Done():
		}
	}()
}

func maintenanceActionLabel(id string) string {
	labels := map[string]string{"app-update": "软件更新", "up-xray": "Xray 内核更新", "up-sing": "sing-box 内核更新", "up-mihomo": "Mihomo 内核更新", "export-cfg": "导出配置", "export-diag": "导出诊断", "clean-tun": "清理 TUN"}
	if label := labels[id]; label != "" {
		return label
	}
	return id
}
