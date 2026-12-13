// Command render exports the actual native UI for layout review without input
// automation or access to the user's desktop or configuration.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/rainui"
)

func main() {
	dir := flag.String("out", "artifacts/render", "output directory")
	appearance := flag.String("appearance-dir", "", "Independent reference appearance directory")
	subscriptions := flag.Bool("subscriptions", false, "Check only subscription disclosure, actions and resume")
	shell := flag.Bool("shell", false, "Check source shell, real metadata presentation, history and node inspector with isolated fixtures")
	telemetry := flag.Bool("telemetry", false, "Check cached traffic, incremental logs and narrow layouts with isolated fixtures")
	controls := flag.Bool("controls", false, "Check source theme, controls and overlays with isolated fixtures")
	glassControls := flag.Bool("glass-controls", false, "Check wallpaper material sliders at their endpoints and in narrow layouts")
	theme := flag.Bool("theme", false, "Check the full-page theme at the reference viewport")
	motion := flag.Bool("motion", false, "Check source page entry, slider, switch and feedback intermediate frames")
	overlays := flag.Bool("overlays", false, "Check source dialogs, wallpaper, selection and input states")
	usage := flag.Bool("usage", false, "Check true/absent usage, card-only blur and connection UI states")
	disclosure := flag.Bool("disclosure", false, "Check stable subscription panels and source node-sheet transitions in a hidden window")
	hero := flag.Bool("hero", false, "Check zero-shade legibility and source orb/wave rendering in a hidden window")
	memory := flag.Bool("memory", false, "Check actual resident memory presentation and suspend/resume in a hidden window")
	resources := flag.Bool("resources", false, "Check independent cache invalidation and release without screenshots")
	connection := flag.Bool("connection", false, "Check actual connection activation and cancellation in an isolated hidden window")
	geometry := flag.Bool("geometry", false, "Export actual overview layout across matched source fixtures in a hidden window")
	connectivity := flag.Bool("connectivity", false, "Check service summaries and drawer states using isolated results in a hidden window")
	timingOnly := flag.Bool("timing-only", false, "Record hidden transition timings without GPU readback or screenshots")
	checkScale := flag.Float64("scale", 0, "Hidden layout render scale: 1, 1.25, 1.5 or 2; zero uses the monitor scale")
	flag.Parse()
	if *checkScale != 0 && *checkScale != 1 && *checkScale != 1.25 && *checkScale != 1.5 && *checkScale != 2 {
		fmt.Fprintln(os.Stderr, "unsupported hidden layout scale")
		os.Exit(1)
	}
	out, err := filepath.Abs(*dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	data, err := os.MkdirTemp("", "RainGo-render-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer os.RemoveAll(data)
	if *timingOnly && !*disclosure {
		fmt.Fprintln(os.Stderr, "--timing-only requires --disclosure")
		os.Exit(1)
	}
	if err := rainui.Run(data, rainui.Options{Check: true, CheckScale: *checkScale, SubscriptionCheck: *subscriptions, ShellCheck: *shell, TelemetryCheck: *telemetry, ControlsCheck: *controls || *theme || *glassControls, GlassControlsCheck: *glassControls, ThemeCheck: *theme, MotionCheck: *motion, OverlayCheck: *overlays, UsageCheck: *usage, DisclosureCheck: *disclosure, HeroCheck: *hero, MemoryCheck: *memory, ResourceCheck: *resources, ConnectionCheck: *connection, GeometryCheck: *geometry || *connectivity, ConnectivityCheck: *connectivity, TimingOnly: *timingOnly, CaptureDir: out, AppearanceDir: *appearance}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
