//go:build windows && amd64

package ui

import (
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver/vulkan"
)

func (g *graphicsDriverCreatorImpl) newVulkan() (graphicsdriver.Graphics, error) {
	return vulkan.NewGraphics()
}
