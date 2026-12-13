package rainui

// Native source texture-quads and rounded-mask composition. Raster backing
// dimensions affect sample-coordinate normalization, not image allocation.
import (
	"image"
	"math"

	"github.com/hajimehoshi/ebiten/v2"
)

var waveQuadIndices = [6]uint32{0, 1, 2, 2, 1, 3}

// The engine copies vertices/uniform values when submitting a draw. Retain
// only this small current submission buffer, never an animation-frame atlas.
type waveDrawScratch struct {
	vertices                          [4]ebiten.Vertex
	clamp                             [4]float32
	backing, stage, size, origin      [2]float32
	radius, opacity, masked, aa, edge [1]float32
	recorded, white                   [1]float32
	tileOptions, maskOptions          ebiten.DrawTrianglesShaderOptions
}

func (v *waveDrawScratch) drawTile(dst, tile *ebiten.Image, q waveRecordedQuad, backing, stage, size []float32, radius, opacity, masked float32, shader *ebiten.Shader) {
	vertices, _, aa, edge := waveCompositorVerticesInto(v.vertices[:0], v.clamp[:], q, tile.Bounds(), backing)
	if len(vertices) == 0 {
		return
	}
	if v.tileOptions.Uniforms == nil {
		v.tileOptions.Uniforms = map[string]any{
			"TileOrigin": v.origin[:], "TileSize": v.backing[:], "TextureClamp": v.clamp[:], "Stage": v.stage[:], "StageSize": v.size[:],
			"Radius": v.radius[:], "Opacity": v.opacity[:], "Masked": v.masked[:], "RightAA": v.aa[:], "RightEdge": v.edge[:],
		}
	}
	copy(v.backing[:], backing)
	copy(v.stage[:], stage)
	copy(v.size[:], size)
	v.radius[0], v.opacity[0], v.masked[0], v.aa[0], v.edge[0] = radius, opacity, masked, aa, edge
	v.tileOptions.Images[0] = tile
	dst.DrawTrianglesShader32(vertices, waveQuadIndices[:], shader, &v.tileOptions)
	v.tileOptions.Images[0] = nil
}

func (v *waveDrawScratch) drawMaskTile(dst, composed, mask *ebiten.Image, q waveRecordedQuad, backing, stage, size []float32, radius, white float32, shader *ebiten.Shader) {
	vertices, _, _, _ := waveCompositorVerticesInto(v.vertices[:0], v.clamp[:], q, mask.Bounds(), backing)
	if len(vertices) == 0 {
		return
	}
	if v.maskOptions.Uniforms == nil {
		v.recorded[0] = 1
		v.maskOptions.Blend = ebiten.BlendCopy
		v.maskOptions.Uniforms = map[string]any{"Recorded": v.recorded[:], "TileSize": v.backing[:], "TextureClamp": v.clamp[:], "White": v.white[:], "Stage": v.stage[:], "StageSize": v.size[:], "Radius": v.radius[:]}
	}
	copy(v.backing[:], backing)
	copy(v.stage[:], stage)
	copy(v.size[:], size)
	v.radius[0], v.white[0] = radius, white
	v.maskOptions.Images[0], v.maskOptions.Images[1] = composed, mask
	dst.DrawTrianglesShader32(vertices, waveQuadIndices[:], shader, &v.maskOptions)
	v.maskOptions.Images[0], v.maskOptions.Images[1] = nil, nil
}

// Draw one cached native raster tile. The backing dimensions participate only
// in texture-coordinate quantization; the image owns just its compact content.
// The same entry is checked against the independent original full viewport.
func waveDrawTile(dst, tile *ebiten.Image, q waveRecordedQuad, backing, stage, size []float32, radius, opacity, masked float32, shader *ebiten.Shader) {
	vertices, clamp, aa, edge := waveCompositorVertices(q, tile.Bounds(), backing)
	if len(vertices) == 0 {
		return
	}
	dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, shader, &ebiten.DrawTrianglesShaderOptions{Images: [4]*ebiten.Image{tile}, Uniforms: map[string]any{
		"TileOrigin": []float32{0, 0}, "TileSize": backing, "TextureClamp": clamp, "Stage": stage, "StageSize": size, "Radius": radius, "Opacity": opacity, "Masked": masked, "RightAA": aa, "RightEdge": edge,
	}})
}

func waveDrawMaskTile(dst, composed, mask *ebiten.Image, q waveRecordedQuad, backing, stage, size []float32, radius, white float32, shader *ebiten.Shader) {
	vertices, clamp, _, _ := waveCompositorVertices(q, mask.Bounds(), backing)
	if len(vertices) == 0 {
		return
	}
	dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, shader, &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Images: [4]*ebiten.Image{composed, mask}, Uniforms: map[string]any{
		"Recorded": float32(1), "TileSize": backing, "TextureClamp": clamp, "White": white, "Stage": stage, "StageSize": size, "Radius": radius,
	}})
}

func waveDrawMask(dst *ebiten.Image, shader *ebiten.Shader, stage, size []float32, scale float32, colorizer []float32) {
	// FillRRectOp's normalized coverage mesh supplies local gradient coordinates
	// before interpolation. A full-tile gradient quad changes rounding at some
	// interior columns even when its mathematical plane is the same.
	w, h := size[0]/scale, size[1]/scale
	sx, sy := w*.5*scale, h*.5*scale
	cx, cy := stage[0]+sx, stage[1]+sy
	px, py := 1/sx, 1/sy
	rx, ry := float32(16)*(2/w), float32(16)*(2/h)
	ax, ay := px*.5, py*.5
	gradient := float32(1) / w
	vertices := make([]ebiten.Vertex, len(ovalCoverageVertices))
	for i, a := range ovalCoverageVertices {
		vx := float32(math.FMA(float64(a[2]), float64(rx), float64(a[0]))) + a[4]*ax
		vy := float32(math.FMA(float64(a[3]), float64(ry), float64(a[1]))) + a[5]*ay
		tx := float32(math.FMA(float64(vx), .5, .5))
		localX := w * tx
		t := localX * gradient
		vertices[i] = ebiten.Vertex{DstX: float32(math.FMA(float64(vx), float64(sx), float64(cx))), DstY: float32(math.FMA(float64(vy), float64(sy), float64(cy))), Custom0: t, ColorA: 1}
	}
	dst.DrawTrianglesShader32(vertices, ovalCoverageIndices[:], shader, &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Uniforms: map[string]any{"Stage": stage, "StageSize": size, "Colorizer": colorizer, "Radius": 16 * scale, "RasterOnly": float32(1)}})
}

func waveCompositorVertices(q waveRecordedQuad, tile image.Rectangle, resourceSize ...[]float32) ([]ebiten.Vertex, []float32, float32, float32) {
	return waveCompositorVerticesInto(make([]ebiten.Vertex, 0, 4), make([]float32, 4), q, tile, resourceSize...)
}

func waveCompositorVerticesInto(reuse []ebiten.Vertex, clamp []float32, q waveRecordedQuad, tile image.Rectangle, resourceSize ...[]float32) ([]ebiten.Vertex, []float32, float32, float32) {
	sx, sy := q.Transform[0], q.Transform[5]
	dx, dy := q.Transform[3]-float32(q.Pass[0]), q.Transform[7]-float32(q.Pass[1])
	l, t, w, h := float32(q.Rect[0]), float32(q.Rect[1]), float32(q.Rect[2]), float32(q.Rect[3])
	vl, vt, vr, vb := float32(q.Visible[0]), float32(q.Visible[1]), float32(q.Visible[0]+q.Visible[2]), float32(q.Visible[1]+q.Visible[3])
	if q.Clip[2] > 0 && q.Clip[3] > 0 {
		ix, iy := 1/sx, 1/sy
		cl := float32(float32(q.Clip[0]-q.Pass[0])-dx) * ix
		ct := float32(float32(q.Clip[1]-q.Pass[1])-dy) * iy
		cw, ch := float32(q.Clip[2])*ix, float32(q.Clip[3])*iy
		vl, vt = max(vl, cl), max(vt, ct)
		vr, vb = min(vr, cl+cw), min(vb, ct+ch)
	}
	if vr <= vl || vb <= vt {
		return nil, nil, 0, 0
	}
	ul, ut, uw, uh := q.Texture[0], q.Texture[1], q.Texture[2], q.Texture[3]
	kx, ky := w/uw, h/uh
	u0, v0 := ul+(vl-l)/kx, ut+(vt-t)/ky
	uw -= ((vl-l)/kx + (l+w-vr)/kx)
	uh -= ((vt-t)/ky + (t+h-vb)/ky)
	right := q.Rect[0]+q.Rect[2] == q.LayerRect[0]+q.LayerRect[2]
	bottom := q.Rect[1]+q.Rect[3] == q.LayerRect[1]+q.LayerRect[3]
	validW, validH := float32(tile.Dx()), float32(tile.Dy())
	if right {
		validW = min(validW, q.Texture[0]+q.Texture[2])
	}
	if bottom {
		validH = min(validH, q.Texture[1]+q.Texture[3])
	}
	strict := validW < float32(tile.Dx()) && u0+uw > validW-.5 || validH < float32(tile.Dy()) && v0+uh > validH-.5
	if strict {
		remap := func(lo, hi, src, span, valid float32) (float32, float32) {
			scale := (hi - lo) / span
			translate := lo - float32(src*scale)
			dstHi := float32(math.FMA(float64(valid), float64(scale), float64(translate)))
			back := valid / (dstHi - translate)
			bias := -float32(translate * back)
			a := float32(math.FMA(float64(lo), float64(back), float64(bias)))
			b := float32(math.FMA(float64(hi), float64(back), float64(bias)))
			return a, b - a
		}
		u0, uw = remap(vl, vr, u0, uw, validW)
		v0, uh = remap(vt, vb, v0, uh, validH)
	}
	vertices := reuse[:0]
	textureW, textureH := float32(tile.Dx()), float32(tile.Dy())
	if len(resourceSize) > 0 {
		textureW, textureH = resourceSize[0][0], resourceSize[0][1]
	}
	for _, p := range [][4]float32{{vl, vt, u0, v0}, {vl, vb, u0, v0 + uh}, {vr, vt, u0 + uw, v0}, {vr, vb, u0 + uw, v0 + uh}} {
		vertices = append(vertices, ebiten.Vertex{DstX: float32(math.FMA(float64(p[0]), float64(sx), float64(dx))), DstY: float32(math.FMA(float64(p[1]), float64(sy), float64(dy))), Custom0: p[2] * (1 / textureW), Custom1: p[3] * (1 / textureH), ColorA: 1})
	}
	aa := float32(0)
	if right && math.Abs(float64(vr-(l+w))) < 1.0/1024 {
		aa = 1
	}
	clamp[0], clamp[1], clamp[2], clamp[3] = .5, .5, validW-.5, validH-.5
	return vertices, clamp, aa, vertices[2].DstX
}
