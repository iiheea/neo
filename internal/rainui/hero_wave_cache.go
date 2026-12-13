package rainui

import (
	"fmt"
	"image"
	"math"
	"slices"

	"github.com/hajimehoshi/ebiten/v2"
)

// Keep only the current front and back SVG rasters. Animation time, opacity,
// placement, clip and backing-allocation size are compositor inputs, not paint
// keys: changing any of those must not create another raster or retain frames.
// The independent overlapping tile borders are preserved for source sampling.
type waveRasterCache struct {
	layers         [2]*waveCachedRaster
	builds, paints int
}

type waveRasterTile struct {
	bounds image.Rectangle
	image  *ebiten.Image
}

type waveCachedRaster struct {
	spec  waveRasterSpec
	tiles []waveRasterTile
}

func (c *waveCachedRaster) matches(s waveRasterSpec) bool {
	return c != nil && c.spec.width == s.width && c.spec.height == s.height &&
		c.spec.scale == s.scale && c.spec.scaleY == s.scaleY &&
		c.spec.front == s.front && c.spec.extent == s.extent && slices.Equal(c.spec.tiles, s.tiles)
}

func (c *waveCachedRaster) dispose() {
	if c == nil {
		return
	}
	for i := range c.tiles {
		c.tiles[i].image.Dispose()
		c.tiles[i].image = nil
	}
	c.tiles = nil
}

func (c *waveRasterCache) dispose() {
	for i, layer := range c.layers {
		layer.dispose()
		c.layers[i] = nil
	}
}

func (c *waveRasterCache) bytes() int64 {
	var total int64
	for _, layer := range c.layers {
		if layer != nil {
			for _, tile := range layer.tiles {
				total += imageBytes(tile.image)
			}
		}
	}
	return total
}

func (c *waveRasterCache) raster(spec waveRasterSpec, shader *ebiten.Shader) (*waveCachedRaster, error) {
	if spec.scaleY == 0 {
		spec.scaleY = spec.scale
	}
	if len(spec.tiles) == 0 {
		spec.tiles = []image.Rectangle{{Max: spec.extent}}
	}
	index := 0
	if spec.front {
		index = 1
	}
	if c.layers[index].matches(spec) {
		return c.layers[index], nil
	}
	for _, value := range []float64{spec.width, spec.height, spec.scale, spec.scaleY} {
		if value <= 0 || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("invalid native wave cache geometry")
		}
	}
	if shader == nil || spec.extent.X <= 0 || spec.extent.Y <= 0 || spec.extent.X > 16384 || spec.extent.Y > 16384 {
		return nil, fmt.Errorf("invalid native wave cache extent or shader")
	}
	for i, tile := range spec.tiles {
		if tile.Empty() || tile.Min.X < 0 || tile.Min.Y < 0 || tile.Dx() > 16384 || tile.Dy() > 16384 || !tile.Overlaps(image.Rectangle{Max: spec.extent}) {
			return nil, fmt.Errorf("invalid native wave cache tile %d", i)
		}
		if slices.Contains(spec.tiles[:i], tile) {
			return nil, fmt.Errorf("duplicate native wave cache tile %d", i)
		}
	}
	// Own the key. A caller may reuse its geometry buffer for the next resize.
	spec.tiles = slices.Clone(spec.tiles)
	spec.retainBounds = true
	next := &waveCachedRaster{spec: spec, tiles: make([]waveRasterTile, 0, len(spec.tiles))}
	for _, bounds := range spec.tiles {
		single := spec
		single.tiles = []image.Rectangle{bounds}
		img, err := waveRasterImage(single, shader)
		if err != nil {
			next.dispose()
			return nil, err
		}
		next.tiles = append(next.tiles, waveRasterTile{bounds: bounds, image: img})
	}
	// Replace only after the new layer is complete. No historical sizes or
	// animation frames survive the replacement; the other layer stays valid.
	c.layers[index].dispose()
	c.layers[index] = next
	c.builds++
	c.paints += len(next.tiles)
	return next, nil
}
