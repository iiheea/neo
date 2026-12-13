package rainui

// Tile coverage follows Chromium's TilingCoverageIterator and
// TileBasedLayerImpl. BSD-3-Clause; see licenses/Chromium-BSD-3-Clause.txt.
// These are paint/composition inputs, never source screenshots or frame caches.
import (
	"image"
	"math"
)

type waveCompositorLayer struct {
	Front     bool
	Bounds    struct{ Width, Height int }
	MaxScale  float32
	Visible   [4]int
	Transform [16]float32
	Tiles     []struct {
		Geometry, Rect [4]int
		Raster         [2]float32
		Quads          []waveRecordedQuad
		Memory         int
		ResourceSize   [2]float32
	}
	TilingRect   [4]int
	TargetOrigin [2]float32
}

type waveRecordedQuad struct {
	Rect, Visible, Pass, Clip, LayerRect [4]int
	Texture                              [4]float32
	Transform                            [16]float32
	Opacity                              float32
	RoundedClip                          [5]float32
}

func waveEnclosingRect(x, y, w, h float32) image.Rectangle {
	return image.Rect(int(math.Floor(float64(x))), int(math.Floor(float64(y))), int(math.Ceil(float64(x+w))), int(math.Ceil(float64(y+h))))
}

// Generate the same source-space tile geometry before its visible clip and
// rounded texture sampling. Clip/pass are the caller's actual render target.
func waveLayerQuads(l waveCompositorLayer, clip, pass [4]int, root [16]float32) []waveRecordedQuad {
	return waveLayerQuadsInto(nil, l, clip, pass, root)
}

func waveLayerQuadsInto(reuse []waveRecordedQuad, l waveCompositorLayer, clip, pass [4]int, root [16]float32) []waveRecordedQuad {
	if len(l.Tiles) == 0 || l.MaxScale <= 0 || root[0] <= 0 || root[5] <= 0 {
		return nil
	}
	s := l.MaxScale
	tr := l.TilingRect
	raster := l.Tiles[0].Raster
	invX, invY := 1/raster[0], 1/raster[1]
	recorded := waveEnclosingRect(float32(tr[0])*invX, float32(tr[1])*invY, float32(tr[2])*invX, float32(tr[3])*invY).Intersect(image.Rect(0, 0, l.Bounds.Width, l.Bounds.Height))
	maximum := waveEnclosingRect(float32(recorded.Min.X)*s, float32(recorded.Min.Y)*s, float32(recorded.Dx())*s, float32(recorded.Dy())*s)
	visible := waveEnclosingRect(float32(l.Visible[0])*s, float32(l.Visible[1])*s, float32(l.Visible[2])*s, float32(l.Visible[3])*s).Intersect(image.Rect(0, 0, int(math.Ceil(float64(float32(l.Bounds.Width)*s))), int(math.Ceil(float64(float32(l.Bounds.Height)*s)))))
	coverage := visible.Intersect(maximum)
	offset := visible.Min
	full := image.Rect(-offset.X, -offset.Y, int(math.Ceil(float64(float32(l.Bounds.Width)*s)))-offset.X, int(math.Ceil(float64(float32(l.Bounds.Height)*s)))-offset.Y)
	// GetScaledDrawTransform first rounds the inverse and multiplication to
	// float32. Keep the axis translation separate from that inverse step.
	inv := 1 / s
	sx, sy := (l.Transform[0]/root[0])*inv, (l.Transform[5]/root[5])*inv
	dx, dy := (l.Transform[3]-root[3])/root[0], (l.Transform[7]-root[7])/root[5]
	transform := [16]float32{sx, 0, 0, float32(math.FMA(float64(offset.X), float64(sx), float64(dx))), 0, sy, 0, float32(math.FMA(float64(offset.Y), float64(sy), float64(dy))), 0, 0, 1, 0, 0, 0, 0, 1}
	var result []waveRecordedQuad
	if cap(reuse) < len(l.Tiles) {
		result = make([]waveRecordedQuad, len(l.Tiles))
	} else {
		result = reuse[:len(l.Tiles)]
		clear(result)
	}
	var previous image.Rectangle
	for i, tile := range l.Tiles {
		t := image.Rect(tile.Rect[0], tile.Rect[1], tile.Rect[0]+tile.Rect[2], tile.Rect[1]+tile.Rect[3])
		b := t.Intersect(image.Rect(tr[0], tr[1], tr[0]+tr[2], tr[1]+tr[3]))
		scx, scy := tile.Raster[0]*(1/s), tile.Raster[1]*(1/s)
		x, y := float32(b.Min.X)+.5, float32(b.Min.Y)+.5
		w, h := float32(b.Dx())-1, float32(b.Dy())-1
		x -= 1.0 / 1024
		y -= 1.0 / 1024
		w += 2.0 / 1024
		h += 2.0 / 1024
		ix, iy := 1/scx, 1/scy
		x, y, w, h = x*ix, y*iy, w*ix, h*iy
		g := image.Rect(int(math.Ceil(float64(x))), int(math.Ceil(float64(y))), int(math.Floor(float64(x+w))), int(math.Floor(float64(y+h))))
		if b.Min.X == tr[0] {
			g.Min.X = maximum.Min.X
		}
		if b.Min.Y == tr[1] {
			g.Min.Y = maximum.Min.Y
		}
		if b.Max.X == tr[0]+tr[2] {
			g.Max.X = maximum.Max.X
		}
		if b.Max.Y == tr[1]+tr[3] {
			g.Max.Y = maximum.Max.Y
		}
		g = g.Intersect(coverage)
		if g.Empty() {
			continue
		}
		if !previous.Empty() {
			if b.Min.X == tr[0] {
				g.Min.X, g.Min.Y = max(g.Min.X, coverage.Min.X), max(g.Min.Y, previous.Max.Y)
			} else {
				g.Min.X, g.Min.Y = max(g.Min.X, previous.Max.X), max(g.Min.Y, previous.Min.Y)
			}
		}
		previous = g
		q := g.Sub(offset)
		result[i] = waveRecordedQuad{Rect: [4]int{q.Min.X, q.Min.Y, q.Dx(), q.Dy()}, Visible: [4]int{q.Min.X, q.Min.Y, q.Dx(), q.Dy()}, LayerRect: [4]int{full.Min.X, full.Min.Y, full.Dx(), full.Dy()}, Clip: clip, Pass: pass, Transform: transform,
			Texture: [4]float32{float32(g.Min.X)*scx - float32(t.Min.X), float32(g.Min.Y)*scy - float32(t.Min.Y), float32(g.Dx()) * scx, float32(g.Dy()) * scy}}
	}
	return result
}
