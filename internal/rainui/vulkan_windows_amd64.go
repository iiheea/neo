//go:build windows && amd64

package rainui

import (
	"embed"
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"io/fs"
)

//go:embed shaders/vulkan/*.spv shaders/vulkan/kage-spirv.json
var nativeVulkanAssets embed.FS

var nativeVulkanAssetError error

func init() {
	ebiten.DisableNativeGamepadPolling()
	files, err := fs.Sub(nativeVulkanAssets, "shaders/vulkan")
	if err != nil {
		nativeVulkanAssetError = err
		return
	}
	if err = ebiten.RegisterVulkanShaderPack(files); err != nil {
		nativeVulkanAssetError = err
		return
	}
	names, err := fs.Glob(resources, "shaders/*.kage")
	if err != nil {
		nativeVulkanAssetError = err
		return
	}
	for _, name := range names {
		code, err := resources.ReadFile(name)
		if err == nil {
			err = ebiten.ValidateVulkanShaderSource(code)
		}
		if err != nil {
			nativeVulkanAssetError = fmt.Errorf("%s: %w", name, err)
			return
		}
	}
}
