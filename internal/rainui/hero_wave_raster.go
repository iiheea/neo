package rainui

import (
	"fmt"
	"image"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

// Native SVG raster construction. The animated compositor consumes the
// resulting full-resolution image; it never calls this builder per frame.
// Primitive and complete-layer acceptance are deliberately separate.
type waveRasterSpec struct {
	width, height, scale float64
	scaleY               float64
	front                bool
	extent               image.Point
	// Original raster tiles include overlapping border texels. Their absolute
	// origins are part of the paint transform and dither coordinates.
	tiles []image.Rectangle
	// retainBounds keeps one original tile's entire overlapping border in its
	// own image. Animation sampling must not replace it with a neighbour's
	// separately rounded paint result. Used by the native cache compositor.
	retainBounds bool
}

func waveGradientValue(p wavePoint, origin image.Point, sx, sy, gx, gy, gt float32) float32 {
	ix, iy := 1/sx, 1/sy
	tx, ty := float32(origin.X)*ix, float32(origin.Y)*iy
	lx := float32(math.FMA(float64(p.x), float64(ix), float64(tx)))
	ly := float32(math.FMA(float64(p.y), float64(iy), float64(ty)))
	return float32(math.FMA(float64(gy), float64(ly), float64(float32(gx*lx)))) + gt
}

func waveRasterPaint(spec waveRasterSpec, stroke bool, shader *ebiten.Shader) (*ebiten.Image, error) {
	if spec.width <= 0 || spec.height <= 0 || spec.scale <= 0 || spec.extent.X <= 0 || spec.extent.Y <= 0 || spec.extent.X > 16384 || spec.extent.Y > 16384 {
		return nil, fmt.Errorf("invalid native wave raster size")
	}
	scaleY := spec.scaleY
	if scaleY == 0 {
		scaleY = spec.scale
	}
	sx, sy := float32(spec.width/420)*float32(spec.scale), float32(spec.height/220)*float32(scaleY)
	edges, bounds := waveFillEdges(spec.front, sx, sy)
	if stroke {
		edges, bounds = waveStrokeEdges(spec.front, sx, sy)
	}
	useAtlas := bounds.Dx()*bounds.Dy() <= 256*256 && max(bounds.Dx(), bounds.Dy()) <= 1024
	bx, bw, lo, hi, dither := float32(136.04151916503906), float32(283.95849609375), float32(23.0/255), float32(5.0/255), float32(1)
	if spec.front {
		bx, bw, lo = 169.34375, 250.65625, 28.0/255
	}
	u := float32(1 / float32(math.Sqrt(2)))
	u *= u
	gx, gy, gt := u*(1/bw), u*(1/float32(220)), u*(-bx*(1/bw))
	if stroke {
		lo = 56.0 / 255
		if spec.front {
			lo = 71.0 / 255
		}
		hi, dither, gx, gy, gt = lo, 0, 0, 0, 0
	}
	var mask *ebiten.Image
	var points []ebiten.Vertex
	var indices []uint32
	if useAtlas {
		coverage := waveAtlasScan(edges, bounds, spec.extent.X, spec.extent.Y)
		mask = ebiten.NewImageFromImage(coverage)
		defer mask.Dispose()
		for _, p := range []wavePoint{{float32(bounds.Min.X), float32(bounds.Min.Y)}, {float32(bounds.Max.X), float32(bounds.Min.Y)}, {float32(bounds.Min.X), float32(bounds.Max.Y)}, {float32(bounds.Max.X), float32(bounds.Max.Y)}} {
			points = append(points, ebiten.Vertex{DstX: p.x, DstY: p.y, SrcX: p.x, SrcY: p.y, ColorG: 1, ColorA: 1})
		}
		indices = []uint32{0, 1, 2, 2, 1, 3}
	} else {
		inner, outer := waveFillRampsAtScale(spec.front, sx, sy)
		if stroke {
			inner, outer = waveStrokeRampsAtScale(spec.front, sx, sy)
		}
		triangles, err := waveSweepTriangles(inner)
		if err != nil {
			return nil, err
		}
		add := func(p wavePoint, c float32) {
			points = append(points, ebiten.Vertex{DstX: p.x, DstY: p.y, ColorG: c, ColorA: 1})
		}
		for _, q := range triangles {
			for _, p := range q {
				add(p, 1)
			}
		}
		left, top, right, bottom := inner[0].x, inner[0].y, inner[0].x, inner[0].y
		for _, p := range inner {
			left, top, right, bottom = min(left, p.x), min(top, p.y), max(right, p.x), max(bottom, p.y)
		}
		horizontal := right-left > bottom-top
		for i := range inner {
			a, b := i, (i+1)%len(inner)
			reverse := outer[a].y > outer[b].y || outer[a].y == outer[b].y && outer[a].x > outer[b].x
			if horizontal {
				reverse = outer[a].x > outer[b].x || outer[a].x == outer[b].x && outer[a].y < outer[b].y
			}
			if reverse {
				a, b = b, a
			}
			add(outer[a], 0)
			add(outer[b], 0)
			add(inner[b], 1)
			add(outer[a], 0)
			add(inner[b], 1)
			add(inner[a], 1)
		}
		indices = make([]uint32, len(points))
		for i := range indices {
			indices[i] = uint32(i)
		}
	}
	paintTiles := spec.tiles
	if len(paintTiles) == 0 {
		paintTiles = []image.Rectangle{{Max: spec.extent}}
	}
	resultBounds := image.Rectangle{Max: spec.extent}
	if spec.retainBounds {
		if len(paintTiles) != 1 {
			return nil, fmt.Errorf("retained wave raster requires one tile")
		}
		resultBounds = paintTiles[0]
	}
	result := newRenderSurface(resultBounds)
	vertices := make([]ebiten.Vertex, len(points))
	for _, tileRect := range paintTiles {
		if tileRect.Dx() <= 0 || tileRect.Dy() <= 0 {
			result.Dispose()
			return nil, fmt.Errorf("invalid original wave tile")
		}
		origin := tileRect.Min
		tile := newRenderSurface(image.Rect(0, 0, tileRect.Dx(), tileRect.Dy()))
		for i, src := range points {
			p := wavePoint{src.DstX - float32(origin.X), src.DstY - float32(origin.Y)}
			vertices[i] = src
			vertices[i].DstX, vertices[i].DstY = p.x, p.y
			vertices[i].ColorR = waveGradientValue(p, origin, sx, sy, gx, gy, gt)
		}
		atlas := float32(0)
		if useAtlas {
			atlas = 1
		}
		tile.DrawTrianglesShader32(vertices, indices, shader, &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Images: [4]*ebiten.Image{mask}, Uniforms: map[string]any{
			"Colors": []float32{lo, hi}, "Dither": dither, "Atlas": atlas, "Extent": []float32{float32(math.Ceil(spec.width)*spec.scale) - float32(origin.X), float32(math.Floor(spec.height)*scaleY) - float32(origin.Y)},
		}})
		clip := tileRect.Intersect(result.Bounds())
		// A neighbouring tile owns the overlapping outer border. At the first
		// tile the border belongs to the layer itself, including a cropped start.
		for _, other := range paintTiles {
			if other.Min.X < tileRect.Min.X && other.Min.Y == tileRect.Min.Y && other.Max.X >= tileRect.Min.X {
				clip.Min.X = max(clip.Min.X, tileRect.Min.X+1)
			}
			if other.Min.Y < tileRect.Min.Y && other.Min.X == tileRect.Min.X && other.Max.Y >= tileRect.Min.Y {
				clip.Min.Y = max(clip.Min.Y, tileRect.Min.Y+1)
			}
			if other.Min.X > tileRect.Min.X && other.Min.X < tileRect.Max.X && other.Min.Y == tileRect.Min.Y {
				clip.Max.X = min(clip.Max.X, other.Min.X+1)
			}
			if other.Min.Y > tileRect.Min.Y && other.Min.Y < tileRect.Max.Y && other.Min.X == tileRect.Min.X {
				clip.Max.Y = min(clip.Max.Y, other.Min.Y+1)
			}
		}
		if !clip.Empty() {
			src := tile.SubImage(clip.Sub(origin)).(*ebiten.Image)
			op := &ebiten.DrawImageOptions{Blend: ebiten.BlendCopy}
			op.GeoM.Translate(float64(clip.Min.X), float64(clip.Min.Y))
			result.DrawImage(src, op)
		}
		tile.Dispose()
	}
	return result, nil
}

func waveRasterImage(spec waveRasterSpec, shader *ebiten.Shader) (*ebiten.Image, error) {
	fill, err := waveRasterPaint(spec, false, shader)
	if err != nil {
		return nil, err
	}
	stroke, err := waveRasterPaint(spec, true, shader)
	if err != nil {
		fill.Dispose()
		return nil, err
	}
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(fill.Bounds().Min.X), float64(fill.Bounds().Min.Y))
	fill.DrawImage(stroke, op)
	stroke.Dispose()
	return fill, nil
}
