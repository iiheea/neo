package rainui

import (
	"fmt"
	"image"
	"math"
	"slices"

	"github.com/hajimehoshi/ebiten/v2"
)

// Executed inside the hidden real-GPU compositor check. Exercise resizes,
// borrowed caller buffers, rejected requests and release without a second
// Ebitengine run or any production data.
func waveCheckCacheLifecycle(spec waveRasterSpec, shader *ebiten.Shader) error {
	var cache waveRasterCache
	defer cache.dispose()
	spec.front = false
	spec.tiles = slices.Clone(spec.tiles)
	first, err := cache.raster(spec, shader)
	if err != nil {
		return err
	}
	wantTiles := slices.Clone(spec.tiles)
	spec.tiles[0] = image.Rectangle{}
	if !slices.Equal(first.spec.tiles, wantTiles) {
		return fmt.Errorf("wave cache retained a borrowed geometry slice")
	}
	spec.tiles = wantTiles
	frontSpec := spec
	frontSpec.front = true
	front, err := cache.raster(frontSpec, shader)
	if err != nil {
		return err
	}
	var previous *waveCachedRaster = first
	for i := range 4 {
		resized := spec
		resized.width += float64(i+1) / 8
		next, e := cache.raster(resized, shader)
		if e != nil {
			return e
		}
		if next == previous || len(previous.tiles) != 0 || cache.layers[1] != front || cache.builds != i+3 {
			return fmt.Errorf("resizing wave retained old tile images or invalidated the other layer")
		}
		previous = next
	}
	before, builds := cache.bytes(), cache.builds
	for _, invalid := range []waveRasterSpec{
		{width: math.NaN(), height: spec.height, scale: spec.scale, extent: spec.extent},
		{width: spec.width, height: spec.height, scale: math.Inf(1), extent: spec.extent},
		{width: spec.width, height: spec.height, scale: spec.scale, extent: image.Pt(0, 10)},
		{width: spec.width, height: spec.height, scale: spec.scale, extent: spec.extent, tiles: []image.Rectangle{spec.tiles[0], spec.tiles[0]}},
	} {
		if _, e := cache.raster(invalid, shader); e == nil || before != cache.bytes() || builds != cache.builds || cache.layers[0] != previous || cache.layers[1] != front {
			return fmt.Errorf("rejected wave geometry changed the valid cache")
		}
	}
	cache.dispose()
	cache.dispose()
	if cache.bytes() != 0 || cache.layers[0] != nil || cache.layers[1] != nil || len(front.tiles) != 0 || len(previous.tiles) != 0 {
		return fmt.Errorf("leaving wave page retained raster owners")
	}
	return nil
}
