//go:build windows && amd64

package ebiten

import (
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver/vulkan"
	"github.com/hajimehoshi/ebiten/v2/internal/legacyshader"
	"github.com/hajimehoshi/ebiten/v2/internal/ui"
	"io/fs"
)

// DisableNativeGamepadPolling opts out of native controller discovery for a
// desktop application that never uses gamepads. Call before RunGame only.
func DisableNativeGamepadPolling() { ui.DisableNativeGamepadPolling = true }

// RegisterVulkanShaderPack registers build-time compiled SPIR-V assets.
// The Vulkan renderer refuses missing shader assets and never falls back.
func RegisterVulkanShaderPack(files fs.FS) error { return vulkan.RegisterShaderPack(files) }

func ValidateVulkanShaderSource(source []byte) error { return vulkan.ValidateShaderSource(source) }

// NewVulkanShader validates and compiles source metadata for a registered exact
// SPIR-V pack, then releases its compiler graph. It preserves the source unit,
// parameter layout and unused-parameter filtering. Other backends reject it.
func NewVulkanShader(source []byte) (*Shader, error) {
	if err := vulkan.ValidateShaderSource(source); err != nil {
		return nil, err
	}
	ir, unit, err := legacyshader.CompileShader(source)
	if err != nil {
		return nil, err
	}
	return &Shader{shader: ui.NewShader(ir.UniformReflection(), ""), unit: unit}, nil
}

// SetVulkanHiddenPresentationForTesting enables submission to a hidden HWND.
// It never shows or activates the window, and has no effect on other drivers.
// Call before RunGame; ordinary hidden tests and production default to false.
func SetVulkanHiddenPresentationForTesting(enabled bool) {
	vulkan.SetHiddenPresentationForTesting(enabled)
}

// ReadVulkanDebugInfo reports the active native GPU and submitted command counts.
func ReadVulkanDebugInfo() map[string]any {
	g, ok := ui.Get().GraphicsDriverForTesting().(*vulkan.Graphics)
	if !ok {
		return map[string]any{"active": false}
	}
	return g.DebugInfo()
}
