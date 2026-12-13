//go:build windows && amd64

// Command vkcheck exercises native Vulkan without creating a window.
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"rain/internal/vulkan"
	"runtime/debug"
	"time"
)

//go:embed shaders/triangle.vert.spv
var triangleVertex []byte

//go:embed shaders/triangle.frag.spv
var triangleFragment []byte

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run() error {
	out := flag.String("out", "", "new Vulkan evidence directory")
	shaderPack := flag.String("shader-pack", "", "precompiled actual project Kage SPIR-V pack")
	kageSource := flag.String("kage-source", "", "actual project Kage source directory for hash verification")
	probePresentation := flag.Bool("probe-presentation", false, "probe WSI alpha capability with a hidden no-activate HWND, no presentation")
	flag.Parse()
	if *out == "" {
		return fmt.Errorf("--out must name a new evidence directory")
	}
	build, ok := debug.ReadBuildInfo()
	if !ok {
		return fmt.Errorf("Vulkan build metadata unavailable")
	}
	buildSettings := map[string]string{}
	for _, setting := range build.Settings {
		buildSettings[setting.Key] = setting.Value
	}
	if buildSettings["CGO_ENABLED"] != "0" {
		return fmt.Errorf("Vulkan check requires a verified CGO_ENABLED=0 build")
	}
	absolute, err := filepath.Abs(*out)
	if err != nil {
		return err
	}
	if _, err = os.Stat(absolute); !os.IsNotExist(err) {
		return fmt.Errorf("Vulkan output must be a new directory")
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return err
	}
	openDevice := vulkan.Open
	if *probePresentation {
		openDevice = vulkan.OpenForPresentationProbe
	}
	device, err := openDevice()
	if err != nil {
		return err
	}
	defer device.Close()
	tests := []struct {
		Name     string
		W, H     int
		Color    [4]float32
		Expected [4]byte
	}{
		{"transparent", 1, 1, [4]float32{0, 0, 0, 0}, [4]byte{0, 0, 0, 0}},
		{"red", 31, 17, [4]float32{1, 0, 0, 1}, [4]byte{255, 0, 0, 255}},
		{"fractional", 256, 128, [4]float32{.25, .4, .75, 1}, [4]byte{64, 102, 191, 255}},
		{"white", 640, 480, [4]float32{1, 1, 1, 1}, [4]byte{255, 255, 255, 255}},
	}
	rows := []map[string]any{}
	passed := true
	for _, test := range tests {
		pixels, err := device.ClearRGBA(test.W, test.H, test.Color)
		if err != nil {
			return err
		}
		changed, maxError := 0, 0
		for i, b := range pixels {
			delta := int(b) - int(test.Expected[i%4])
			if delta < 0 {
				delta = -delta
			}
			if delta != 0 {
				changed++
			}
			maxError = max(maxError, delta)
		}
		if changed != 0 {
			passed = false
		}
		rows = append(rows, map[string]any{"name": test.Name, "width": test.W, "height": test.H, "changed_channels": changed, "max_error": maxError, "expected": test.Expected, "input_color": test.Color})
		file, err := os.OpenFile(filepath.Join(absolute, test.Name+".png"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		err = png.Encode(file, &image.RGBA{Pix: pixels, Stride: test.W * 4, Rect: image.Rect(0, 0, test.W, test.H)})
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	trianglePixels, err := device.TriangleRGBA(256, 256, [4]float32{}, triangleVertex, triangleFragment)
	if err != nil {
		return err
	}
	changed, maxTriangleError, drawn := 0, 0, 0
	edge := func(ax, ay, bx, by, px, py float64) float64 { return (px-ax)*(by-ay) - (py-ay)*(bx-ax) }
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			px, py := float64(x)+.5, float64(y)+.5
			inside := edge(32, 32, 224, 32, px, py) <= 0 && edge(224, 32, 128, 224, px, py) <= 0 && edge(128, 224, 32, 32, px, py) <= 0
			expected := [4]byte{}
			if inside {
				expected = [4]byte{64, 102, 191, 255}
				drawn++
			}
			for k := 0; k < 4; k++ {
				delta := int(trianglePixels[(y*256+x)*4+k]) - int(expected[k])
				if delta < 0 {
					delta = -delta
				}
				if delta != 0 {
					changed++
				}
				maxTriangleError = max(maxTriangleError, delta)
			}
		}
	}
	if changed != 0 || drawn == 0 {
		passed = false
	}
	rows = append(rows, map[string]any{"name": "spirv_triangle", "width": 256, "height": 256, "changed_channels": changed, "max_error": maxTriangleError, "expected_drawn_pixels": drawn, "graphics_draw_called": true})
	triangleFile, err := os.OpenFile(filepath.Join(absolute, "spirv-triangle.png"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = png.Encode(triangleFile, &image.RGBA{Pix: trianglePixels, Stride: 256 * 4, Rect: image.Rect(0, 0, 256, 256)})
	triangleCloseErr := triangleFile.Close()
	if err != nil {
		return err
	}
	if triangleCloseErr != nil {
		return triangleCloseErr
	}
	if *shaderPack != "" {
		if *kageSource == "" {
			return fmt.Errorf("--kage-source required with --shader-pack")
		}
		kageRows, err := checkKageCircles(device, *shaderPack, *kageSource, absolute)
		if err != nil {
			return err
		}
		rows = append(rows, kageRows...)
	}
	_, invalidErr := device.ClearRGBA(0, 1, [4]float32{})
	if invalidErr == nil {
		return fmt.Errorf("invalid Vulkan surface dimensions were accepted")
	}
	var presentation *vulkan.PresentationInfo
	if *probePresentation {
		info, err := device.ProbePresentation()
		if err != nil {
			return err
		}
		presentation = &info
	}
	report := map[string]any{"scope": "Native Vulkan device, optimal-tiled images, SPIR-V vertex/fragment graphics pipeline, transfer, fence and host readback. Not project UI/presentation or resource acceptance.", "created_at": time.Now().Format(time.RFC3339), "device": device.Info(), "window_created": *probePresentation, "passed": passed, "invalid_dimensions_rejected": true, "cases": rows, "project_vulkan_backend_integrated": false, "original_pixel_acceptance": false, "low_resource_acceptance": false}
	report["presentation_probe"] = presentation
	report["actual_project_kage_executed"] = *shaderPack != ""
	report["build_settings"] = buildSettings
	report["go_version"] = build.GoVersion
	report["instance_requested_api_version"] = "1.1"
	report["validation_layer_enabled"] = false
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executableBytes, err := os.ReadFile(executable)
	if err != nil {
		return err
	}
	report["diagnostic_executable_sha256"] = fmt.Sprintf("%x", sha256.Sum256(executableBytes))
	bytes, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(absolute, "vulkan-check.json"), append(bytes, '\n'), 0600); err != nil {
		return err
	}
	fmt.Println(string(bytes))
	if !passed {
		return fmt.Errorf("Vulkan clear/readback byte comparison failed")
	}
	return nil
}
