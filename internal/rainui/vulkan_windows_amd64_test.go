//go:build windows && amd64

package rainui

import (
	"encoding/json"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

func TestEmbeddedVulkanSourcesMatchCompiledPack(t *testing.T) {
	metadata, err := nativeVulkanAssets.ReadFile("shaders/vulkan/kage-spirv.json")
	if err != nil {
		t.Fatal(err)
	}
	var pack struct {
		Engine  bool `json:"engine_shaders_included"`
		Shaders []struct {
			Name string `json:"shader"`
		} `json:"shaders"`
	}
	if err = json.Unmarshal(metadata, &pack); err != nil {
		t.Fatal(err)
	}
	clear, colour := false, false
	for _, shader := range pack.Shaders {
		clear = clear || shader.Name == "engine-clear.kage"
		colour = colour || shader.Name == "engine-colorm-0-0.kage"
	}
	if !pack.Engine || !clear || !colour {
		t.Fatal("shader pack omitted engine resources required at first draw")
	}
	if nativeVulkanAssetError != nil {
		t.Fatal(nativeVulkanAssetError)
	}
	if err := ebiten.ValidateVulkanShaderSource([]byte("package main\n// deliberately absent shader asset\n")); err == nil {
		t.Fatal("missing compiled asset accepted")
	}
}
