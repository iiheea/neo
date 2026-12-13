package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"

	"rain/internal/maintenance"
	"rain/internal/neoimport"
	"rain/internal/network"
	"rain/internal/platform"
	"rain/internal/rainui"
	"rain/internal/store"
)

func main() {
	if network.HandleAdapterInventory(os.Args[1:]) || maintenance.HandleUpdaterArgs(os.Args[1:]) {
		return
	}

	// UI drawing creates short-lived Go objects. Keep the automatic heap
	// growth target relative to live data, without forcing a collection or
	// trimming the process working set. Explicit runtime settings win.
	if _, configured := os.LookupEnv("GOGC"); !configured {
		debug.SetGCPercent(50)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	base, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := flag.String("data-dir", filepath.Join(base, "Rain"), "Rain data directory")
	startInTray := flag.Bool("tray", false, "Start with the main window hidden in the notification area")
	check := flag.Bool("self-check", false, "Run the isolated native UI navigation check, then exit")
	present := flag.Bool("presentation-check", false, "Exercise native Vulkan shared presentation with an isolated permanently hidden window, then exit")
	preview := flag.Bool("visual-preview", false, "Open isolated visual fixtures without network operations or saved account state")
	measure := flag.Bool("performance-check", false, "Measure isolated UI scenes without screenshots, then exit")
	measurePresent := flag.Bool("performance-present", false, "Include shared GPU presentation in an isolated permanently hidden performance check")
	stabilityCheck := flag.Bool("stability-check", false, "Run a short hidden read-only UI pass using saved data, then exit")
	stabilitySeconds := flag.Int("stability-seconds", 0, "Extend a saved-data stability pass to 30..1800 seconds; requires --stability-check")
	startupCheck := flag.Bool("startup-check", false, "Verify normal saved-data initialization and page rendering in a hidden window without network operations, then exit")
	measureScene := flag.String("performance-scene", "subscriptions", "Isolated performance scenario: subscriptions or overview")
	inspectNeoData := flag.String("inspect-neo-data", "", "Read a Neo data snapshot without writing files and report supported item counts")
	importNeoData := flag.String("import-neo-data", "", "Read Neo data without changing it and import into this independent Rain-Go data directory")
	captures := flag.String("capture-dir", "", "Self-check GPU render capture directory")
	appearance := flag.String("appearance-dir", "", "Read appearance only from an independent reference directory")
	flag.Parse()
	if *stabilitySeconds != 0 && (!*stabilityCheck || *stabilitySeconds < 30 || *stabilitySeconds > 1800) {
		return fmt.Errorf("extended stability duration requires --stability-check and 30..1800 seconds")
	}
	if *present && (*check || *preview || *measure) {
		return fmt.Errorf("--presentation-check requires its own isolated run")
	}
	if *measurePresent && (!*measure || *check || *preview || *present) {
		return fmt.Errorf("--performance-present requires its own --performance-check run")
	}
	if *measure && *measureScene != "subscriptions" && *measureScene != "overview" {
		return fmt.Errorf("unknown performance scenario")
	}
	if *stabilityCheck && (*startupCheck || *check || *preview || *measure || *present || *measurePresent || *inspectNeoData != "" || *importNeoData != "") {
		return fmt.Errorf("--stability-check must run by itself")
	}
	if *startupCheck && (*check || *preview || *measure || *present || *measurePresent || *inspectNeoData != "" || *importNeoData != "") {
		return fmt.Errorf("--startup-check must run by itself")
	}
	if *inspectNeoData != "" && *importNeoData != "" {
		return fmt.Errorf("choose either --inspect-neo-data or --import-neo-data")
	}
	if (*importNeoData != "" || *inspectNeoData != "") && (*check || *preview || *measure || *present || *measurePresent || *stabilityCheck) {
		return fmt.Errorf("Neo data import checks must run by themselves")
	}
	absolute, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	unlock, err := platform.Lock(absolute)
	if err != nil {
		return err
	}
	defer unlock()
	if *importNeoData != "" {
		report, importErr := neoimport.Import(*importNeoData, absolute)
		if importErr != nil {
			return importErr
		}
		fmt.Printf("导入完成：%d 个订阅，%d 个节点（其中手动节点 %d 个）；跳过不兼容节点 %d 个（按协议：%v），无法识别的订阅缓存 %d 份。原版目录未修改。\n",
			report.Subscriptions, report.Nodes, report.ManualNodes, report.SkippedNodes, report.SkippedByScheme, report.UnsupportedSubscriptions)
		return nil
	}
	if *inspectNeoData != "" {
		_, report, inspectErr := neoimport.Read(*inspectNeoData)
		if inspectErr != nil {
			return inspectErr
		}
		fmt.Printf("只读检查：%d 个订阅，%d 个可用节点（其中手动节点 %d 个）；跳过不兼容节点 %d 个（按协议：%v），无法识别的订阅缓存 %d 份。没有写入文件。\n",
			report.Subscriptions, report.Nodes, report.ManualNodes, report.SkippedNodes, report.SkippedByScheme, report.UnsupportedSubscriptions)
		return nil
	}
	if *stabilityCheck || *startupCheck {
		state, loadErr := store.Load(absolute)
		if loadErr != nil {
			return loadErr
		}
		if len(state.Subscriptions) == 0 || len(state.Nodes) == 0 {
			return fmt.Errorf("saved Rain data is empty; stability check stopped")
		}
	}
	if err := rainui.Run(absolute, rainui.Options{StartInTray: *startInTray, StartupCheck: *startupCheck, StabilityCheck: *stabilityCheck, StabilitySeconds: *stabilitySeconds, Check: *check || *present, Preview: *preview, Measure: *measure, MeasurePresentation: *measurePresent, PresentationCheck: *present, MeasureScene: *measureScene, CaptureDir: *captures, AppearanceDir: *appearance}); err != nil {
		if *check || *measure || *present || *stabilityCheck || *startupCheck {
			return err
		}
		platform.Alert(err.Error())
		return err
	}
	return nil
}
