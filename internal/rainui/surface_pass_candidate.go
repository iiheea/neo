package rainui

// Development-only reconstruction of the observed original card render passes.
// Source raster and pass dimensions are derived from CSS paint geometry, never
// expected PNG pixels. This type is only constructed by cmd/surfacecheck.
import (
	"crypto/sha256"
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"image"
	"math"
)

type surfacePassCandidate struct {
	shader       *ebiten.Shader
	shaderDigest string
	paintStored  float32
	vertexUV     bool
	innerClip    float32
}

func newSurfacePassCandidate(storedPaint, vertexUV, innerClip bool) (*surfacePassCandidate, error) {
	code, err := resources.ReadFile("shaders/surface-pass-candidate.kage")
	if err != nil {
		return nil, err
	}
	shader, err := ebiten.NewShader(code)
	if err != nil {
		return nil, err
	}
	paintStored := float32(0)
	if storedPaint {
		paintStored = 1
	}
	inner := float32(0)
	if innerClip {
		inner = 1
	}
	return &surfacePassCandidate{shader: shader, shaderDigest: fmt.Sprintf("%x", sha256.Sum256(code)), paintStored: paintStored, vertexUV: vertexUV, innerClip: inner}, nil
}
func (v *surfacePassCandidate) dispose() { v.shader.Dispose() }
func (v *surfacePassCandidate) paint(dst *ebiten.Image, r rect, radius, scale float64, tint []float32) {
	s := float32(scale)
	size := []float32{float32(r.w) * s, float32(r.h) * s}
	origin := []float32{float32(r.x) * s, float32(r.y) * s}
	ix, iy := int(math.Floor(float64(origin[0]))), int(math.Floor(float64(origin[1])))
	offset := []float32{origin[0] - float32(ix), origin[1] - float32(iy)}
	rw, rh := int(math.Ceil(float64(size[0]))), int(math.Ceil(float64(size[1])))
	pw, ph := int(math.Ceil(float64(offset[0]+float32(rw)))), int(math.Ceil(float64(offset[1]+float32(rh))))
	raster := newRenderSurface(image.Rect(0, 0, pw, ph))
	defer raster.Dispose()
	first := newRenderSurface(image.Rect(0, 0, pw, ph))
	defer first.Dispose()
	second := newRenderSurface(image.Rect(0, 0, pw, ph))
	defer second.Dispose()
	uniforms := map[string]any{"Mode": float32(0), "InnerClip": v.innerClip, "PaintStored": v.paintStored, "Offset": offset, "ShapeSize": size, "RasterSize": []float32{float32(rw), float32(rh)}, "BackingSize": []float32{float32((rw + 63) / 64 * 64), float32((rh + 63) / 64 * 64)}, "Radius": float32(radius) * s, "Tint": tint}
	options := &ebiten.DrawRectShaderOptions{Uniforms: uniforms}
	raster.DrawRectShader(rw, rh, v.shader, options)
	uniforms["Mode"] = float32(1)
	options.Images[0] = raster
	if v.vertexUV {
		uniforms["VertexUV"] = float32(1)
		backing := uniforms["BackingSize"].([]float32)
		vertices := make([]ebiten.Vertex, 4)
		for i, p := range [4][2]float32{{-.5, -.5}, {-.5, float32(rh) + .5}, {float32(rw) + .5, -.5}, {float32(rw) + .5, float32(rh) + .5}} {
			vertices[i] = ebiten.Vertex{DstX: p[0] + offset[0], DstY: p[1] + offset[1], ColorA: 1, Custom0: p[0] * (1 / backing[0]), Custom1: p[1] * (1 / backing[1])}
		}
		first.DrawTrianglesShader32(vertices, waveQuadIndices[:], v.shader, &ebiten.DrawTrianglesShaderOptions{Images: [4]*ebiten.Image{raster}, Uniforms: uniforms})
	} else {
		first.DrawRectShader(pw, ph, v.shader, options)
	}
	uniforms["Mode"] = float32(2)
	options.Images[0] = first
	second.DrawRectShader(pw, ph, v.shader, options)
	op := &ebiten.DrawImageOptions{}
	op.GeoM.Translate(float64(ix), float64(iy))
	dst.DrawImage(second, op)
}
