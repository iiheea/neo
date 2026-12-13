package rainui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2"
)

// This opt-in GPU diagnostic is separate from product rendering. The triangles
// come from a scoped source triangulation port and are not reference pixels.
type waveGPUCase struct {
	Mode      string  `json:"mode"`
	Front     bool    `json:"front"`
	DPR       float64 `json:"dpr"`
	W, H      float64
	Inner     [][2]float32    `json:"inner"`
	Outer     [][2]float32    `json:"outer"`
	Triangles [][3][2]float32 `json:"triangles"`
}

type waveGPUDiagnostic struct {
	cases                            []waveGPUCase
	source                           string
	index                            int
	shader                           *ebiten.Shader
	msaaShader                       *ebiten.Shader
	rasterShader                     *ebiten.Shader
	compositor                       *ebiten.Shader
	textureQuad                      *ebiten.Shader
	stageMask                        *ebiten.Shader
	err                              error
	exact                            int
	combined                         int
	compositedExact, compositedTotal int
	fillImage                        *ebiten.Image
}

func TestWaveNativeGPUOriginalPaint(t *testing.T) {
	source := os.Getenv("RAIN_WAVE_PRIMITIVES")
	input := os.Getenv("RAIN_WAVE_GPU_TRIANGLES")
	if source == "" || input == "" && os.Getenv("RAIN_WAVE_RASTER_BUILDER") == "" {
		t.Skip("requires opt-in original source and diagnostic native triangles")
	}
	v := &waveGPUDiagnostic{source: source}
	var err error
	if input != "" {
		data, readErr := os.ReadFile(input)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = json.Unmarshal(data, &v.cases); err != nil {
			t.Fatal(err)
		}
	} else {
		// The cache-builder regression needs only independent original SVG
		// dimensions and paint names, not a previously exported triangulation.
		data, readErr := os.ReadFile(filepath.Join(source, "reference.json"))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var original struct {
			Cases []struct {
				Name, Kind string
				W, H, DPR  float64
			}
		}
		if err = json.Unmarshal(data, &original); err != nil {
			t.Fatal(err)
		}
		for _, c := range original.Cases {
			mode := ""
			if strings.Contains(c.Name, "-fillpaint-") {
				mode = "fillpaint"
			} else if strings.Contains(c.Name, "-strokepaint-") {
				mode = "strokepaint"
			}
			if mode != "" {
				v.cases = append(v.cases, waveGPUCase{Mode: mode, Front: c.Kind == "front", DPR: c.DPR, W: c.W, H: c.H})
			}
		}
		if len(v.cases) != 64 {
			t.Fatal("native builder requires all 64 independently captured fill/stroke cases")
		}
	}
	if len(v.cases) != 8 && len(v.cases) != 32 && len(v.cases) != 64 {
		t.Fatal("incomplete native GPU cases")
	}
	for i := range v.cases {
		if v.cases[i].W == 0 {
			v.cases[i].W, v.cases[i].H = 658.75, 213.4375
		}
	}
	v.shader, err = ebiten.NewShader([]byte(`//kage:unit pixels
package main
var Colors,Inverse,Gradient,Extent,TileSize vec2
var Dither float
func stored(v float)float{return max(ceil(floor(clamp(v,0,1)*4096)/4096*255-.5),0)/255}
func Fragment(position vec4,texCoord vec2,color vec4)vec4{
 t:=clamp(color.r+.00001,0,1)
 a:=mix(Colors.x,Colors.y,t)
 p:=position.xy-imageDstOrigin()
 edge:=clamp(Extent-p+.5,0,1)
 coverage:=color.g*edge.x*edge.y
 xy:=floor(p)
 // Stay off an exact integer quotient: the source integer tile ownership
 // includes its first border texel, while GPU reciprocal division can round
 // n*(tile-2)/(tile-2) just below n at a shared edge.
 xy-=max(floor((xy-.5)/(TileSize-2)),vec2(0))*(TileSize-2)
 x,y:=xy.x,xy.y
 m:=mod(y,2)*32+mod(x,2)*16+mod(floor(y/2),2)*8+mod(floor(x/2),2)*4+mod(floor(y/4),2)*2+mod(floor(x/4),2)
 lut:=floor((m/64+1.0/128)*255+.5)/255
 rgb:=clamp(a+Dither*(lut-.5)/255,0,a)
 return vec4(stored(rgb*coverage),stored(rgb*coverage),stored(rgb*coverage),stored(a*coverage))
}`))
	if err != nil {
		t.Fatal(err)
	}
	defer v.shader.Dispose()
	v.msaaShader, err = ebiten.NewShader([]byte(`//kage:unit pixels
package main
var Colors,Extent,TileSize,Gradient vec2
var Dither float
func stored(v float)float{return max(ceil(floor(clamp(v,0,1)*4096)/4096*255-.5),0)/255}
func Fragment(position vec4,texCoord vec2,color vec4)vec4{
 p:=position.xy-imageDstOrigin()
 edge:=clamp(Extent-p+.5,0,1)
 cov:=imageSrc0At(texCoord).a*edge.x*edge.y
 t:=clamp(color.r+.00001,0,1)
 a:=mix(Colors.x,Colors.y,t)
 xy:=floor(p)
 xy-=max(floor((xy-.5)/(TileSize-2)),vec2(0))*(TileSize-2)
 x,y:=xy.x,xy.y
 m:=mod(y,2)*32+mod(x,2)*16+mod(floor(y/2),2)*8+mod(floor(x/2),2)*4+mod(floor(y/4),2)*2+mod(floor(x/4),2)
 lut:=floor((m/64+1.0/128)*255+.5)/255
 rgb:=clamp(a+Dither*(lut-.5)/255,0,a)
 return vec4(stored(rgb*cov),stored(rgb*cov),stored(rgb*cov),stored(a*cov))
}`))
	if err != nil {
		t.Fatal(err)
	}
	defer v.msaaShader.Dispose()
	code, e := resources.ReadFile("shaders/hero-wave-raster.kage")
	if e != nil {
		t.Fatal(e)
	}
	v.rasterShader, e = ebiten.NewShader(code)
	if e != nil {
		t.Fatal(e)
	}
	defer v.rasterShader.Dispose()
	code, e = resources.ReadFile("shaders/hero-wave.kage")
	if e != nil {
		t.Fatal(e)
	}
	code = []byte(strings.ReplaceAll(string(code), "\r\n", "\n"))
	if os.Getenv("RAIN_WAVE_UNMASKED") != "" {
		code = []byte(strings.Replace(string(code), "return combined*mask", "return combined", 1))
	}
	if os.Getenv("RAIN_WAVE_MASK_BLEND") != "" {
		code = []byte(strings.Replace(string(code), "return combined*mask", "return floor(combined*mask*255+.5)/255", 1))
	}
	if os.Getenv("RAIN_WAVE_MASK_UNROUNDED") != "" {
		code = []byte(strings.Replace(string(code), "mask=floor(mask*255+.5)/255", "", 1))
	}
	if os.Getenv("RAIN_WAVE_MASK_COVERAGE") != "" {
		code = []byte(strings.Replace(string(code), "mask*=stored8(vec4(coverage)).a", "mask*=coverage", 1))
	}
	if os.Getenv("RAIN_WAVE_MASK_PER_LAYER") != "" {
		s := string(code)
		s = strings.Replace(s, "mask=stored8(vec4(mask*coverage)).a", "mask=stored8(vec4(mask*coverage)).a\n stageMask:=mask", 1)
		s = strings.Replace(s, "a=stored8(a*LayerOpacity.x)", "a=stored8(a*LayerOpacity.x*coverage)", 1)
		s = strings.Replace(s, "b=stored8(b*LayerOpacity.y)", "b=stored8(b*LayerOpacity.y*coverage)", 1)
		s = strings.Replace(s, "return floor(combined*mask*255+.5)/255", "return floor(combined*stageMask*255+.5)/255", 1)
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_FILTER_QUANTIZED") != "" {
		code = []byte(strings.ReplaceAll(string(code), "f:=fract(q)", "f:=floor(fract(q)*256+.5)/256"))
	}
	if os.Getenv("RAIN_WAVE_FILTER_FIXED") != "" {
		s := string(code)
		s = strings.ReplaceAll(s, "f:=fract(q)", "f:=floor(fract(q)*256+.5)\n cross:=floor(f.x*f.y/256+.5)\n weights:=vec4(256-f.x-f.y+cross,f.x-cross,f.y-cross,cross)/256")
		s = strings.Replace(s, "return mix(mix(imageSrc0At(q),imageSrc0At(q+vec2(1,0)),f.x),mix(imageSrc0At(q+vec2(0,1)),imageSrc0At(q+vec2(1,1)),f.x),f.y)", "return floor((imageSrc0At(q)*weights.x+imageSrc0At(q+vec2(1,0))*weights.y+imageSrc0At(q+vec2(0,1))*weights.z+imageSrc0At(q+vec2(1,1))*weights.w)*65535+.5)/65535", 1)
		s = strings.Replace(s, "return mix(mix(imageSrc1AtFromSrc0Pos(q),imageSrc1AtFromSrc0Pos(q+vec2(1,0)),f.x),mix(imageSrc1AtFromSrc0Pos(q+vec2(0,1)),imageSrc1AtFromSrc0Pos(q+vec2(1,1)),f.x),f.y)", "return floor((imageSrc1AtFromSrc0Pos(q)*weights.x+imageSrc1AtFromSrc0Pos(q+vec2(1,0))*weights.y+imageSrc1AtFromSrc0Pos(q+vec2(0,1))*weights.z+imageSrc1AtFromSrc0Pos(q+vec2(1,1))*weights.w)*65535+.5)/65535", 1)
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_TEXEL_DIRECT") != "" {
		s := string(code)
		s = strings.Replace(s, "func backSample", `func waveTexel(p,origin,span vec2,transform vec3,raster vec2)vec2{
  return vec2((p.x-origin.x-transform.x*Scale)*(raster.x/Scale),(p.y-origin.y-transform.y*Scale-span.y*.5)*(raster.y/(Scale*transform.z))+span.y*.5*(raster.y/Scale))-.5
}
func backSample`, 1)
		s = strings.ReplaceAll(s, "q:=uv*imageSrc0Size()-.5\n if BackRaster.x!=0{q=uv*WaveSpan*(BackRaster/Scale)-.5}", "q:=uv")
		s = strings.ReplaceAll(s, "q:=uv*imageSrc1Size()-.5\n if FrontRaster.x!=0{q=uv*WaveSpan*(FrontRaster/Scale)-.5}", "q:=uv")
		s = strings.Replace(s, "backSample(uv)", "backSample(waveTexel(p,origin,span,back,BackRaster))", 1)
		s = strings.Replace(s, "frontSample(uv)", "frontSample(waveTexel(p,origin,span,front,FrontRaster))", 1)
		s = strings.Replace(s, "uv:=waveUV(p,origin,span,back)", "", 1)
		s = strings.Replace(s, "uv=waveUV(p,origin,span,front)", "", 1)
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_SAMPLE_FLOAT") != "" {
		s := string(code)
		s = strings.ReplaceAll(s, "return floor((imageSrc", "return (imageSrc")
		s = strings.ReplaceAll(s, "*weights.w)*65535+.5)/65535", "*weights.w)")
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_SAMPLE_FIXED21") != "" {
		s := string(code)
		s = strings.Replace(s, "func backSample", `func sampleCoordinate(q,origin,size vec2)vec2{
  uv:=(q+.5-origin)/size
  return floor(uv*2097152)/2097152*size+origin-.5
}
func backSample`, 1)
		s = strings.Replace(s, "if BackRaster.x!=0{q=uv*WaveSpan*(BackRaster/Scale)-.5}", "if BackRaster.x!=0{q=uv*WaveSpan*(BackRaster/Scale)-.5}\n q=sampleCoordinate(q,vec2(128,0),vec2(576,256))", 1)
		s = strings.Replace(s, "if FrontRaster.x!=0{q=uv*WaveSpan*(FrontRaster/Scale)-.5}", "if FrontRaster.x!=0{q=uv*WaveSpan*(FrontRaster/Scale)-.5}\n q=sampleCoordinate(q,vec2(256,0),vec2(448,256))", 1)
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_SAMPLE_BYTES") != "" {
		s := string(code)
		for _, call := range []string{"imageSrc0At", "imageSrc1AtFromSrc0Pos"} {
			for _, offset := range []string{"q", "q+vec2(1,0)", "q+vec2(0,1)", "q+vec2(1,1)"} {
				s = strings.ReplaceAll(s, call+"("+offset+")*weights.", "floor("+call+"("+offset+")*255+.5)*weights.")
			}
		}
		s = strings.ReplaceAll(s, ")*65535+.5)/65535", ")*257+.5)/65535")
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_BACK_VERTEX") != "" {
		s := string(code)
		s = strings.Replace(s, "func backSample(uv vec2)vec4", "func backSample(uv vec2)vec4", 1)
		s = strings.Replace(s, "q:=uv*imageSrc0Size()-.5\n if BackRaster.x!=0{q=uv*WaveSpan*(BackRaster/Scale)-.5}", "q:=floor(uv*2097152)/2097152*vec2(576,256)+vec2(128,0)-.5", 1)
		s = strings.Replace(s, "color vec4)vec4", "color,custom vec4)vec4", 1)
		s = strings.Replace(s, "backSample(uv)", "backSample(custom.xy)", 1)
		s = strings.Replace(s, "uv:=waveUV(p,origin,span,back)", "", 1)
		s = strings.Replace(s, "uv=waveUV(p,origin,span,front)", "uv:=waveUV(p,origin,span,front)", 1)
		s = strings.Replace(s, "back:=BackTransform", "", 1)
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_OVER_BYTES") != "" {
		code = []byte(strings.Replace(string(code), "combined:=floor((b+a*(1-b.a))*255+.5)/255", "ab:=floor(a*255+.5)\n bb:=floor(b*255+.5)\n combined:=floor(bb+ab*(1-bb.a/255)+.5)/255", 1))
	}
	if os.Getenv("RAIN_WAVE_SAMPLE_EVEN") != "" {
		s := string(code)
		s = strings.Replace(s, "func backSample", `func sampleEven(v vec2)vec2{
 lo:=floor(v)
 return lo+step(vec2(.5),fract(v))-step(fract(v),vec2(.5))*step(vec2(.5),fract(v))*(1-mod(lo,2))
}
func backSample`, 1)
		s = strings.ReplaceAll(s, "f:=floor(fract(q)*256+.5)", "f:=sampleEven(fract(q)*256)")
		code = []byte(s)
	}
	if os.Getenv("RAIN_WAVE_FRONT_ORIGIN") != "" {
		s := string(code)
		s = strings.Replace(s, "var MaskOnly float", "var MaskOnly float\nvar FrontOrigin vec2", 1)
		s = strings.Replace(s, "uv:=waveUV(p,origin,span,front)", "uv:=(p-FrontOrigin)/vec2(span.x,span.y*front.z)", 1)
		s = strings.Replace(s, "uv=waveUV(p,origin,span,front)", "uv=(p-FrontOrigin)/vec2(span.x,span.y*front.z)", 1)
		if os.Getenv("RAIN_WAVE_BACK_VERTEX") != "" {
			s = strings.Replace(s, "origin:=WaveOrigin", "", 1)
		}
		code = []byte(s)
	}
	v.compositor, e = ebiten.NewShader(code)
	if e != nil {
		t.Fatal(e)
	}
	defer v.compositor.Dispose()
	if os.Getenv("RAIN_WAVE_SOURCE_QUAD") != "" {
		v.textureQuad, e = ebiten.NewShader([]byte(`//kage:unit pixels
package main
var TileOrigin,TileSize vec2
var Opacity,Even,Masked float
func store(v vec4)vec4{return max(ceil(floor(clamp(v,0,1)*4096)/4096*255-.5),0)/255}
func sampleEven(v vec2)vec2{lo:=floor(v);return lo+step(vec2(.5),fract(v))-step(fract(v),vec2(.5))*step(vec2(.5),fract(v))*(1-mod(lo,2))}
func Fragment(position vec4,texCoord vec2,color,custom vec4)vec4{
 uv:=custom.xy
 if TileSize.x!=0{uv=floor(uv*2097152)/2097152}
 q:=uv*TileSize+TileOrigin-.5
 f:=floor(fract(q)*256+.5)
 if Even!=0 {f=sampleEven(fract(q)*256)}
 cross:=floor(f.x*f.y/256+.5)
 w:=vec4(256-f.x-f.y+cross,f.x-cross,f.y-cross,cross)/256
 q=floor(q)+.5+imageSrc0Origin()
 sample:=floor((floor(imageSrc0At(q)*255+.5)*w.x+floor(imageSrc0At(q+vec2(1,0))*255+.5)*w.y+floor(imageSrc0At(q+vec2(0,1))*255+.5)*w.z+floor(imageSrc0At(q+vec2(1,1))*255+.5)*w.w)*257+.5)/65535
 coverage:=1.0
 if Masked!=0{
  p:=position.xy-imageDstOrigin()-vec2(263,0)
  d:=abs(p-vec2(558,184)*.5)-vec2(558,184)*.5+16
  edge:=length(max(d,0))+min(max(d.x,d.y),0)-16
  coverage=clamp(.5-edge,0,1)
 }
 return store(sample*Opacity*coverage)
}`))
		if e != nil {
			t.Fatal(e)
		}
		defer v.textureQuad.Dispose()
		v.stageMask, e = ebiten.NewShader([]byte(`//kage:unit pixels
package main
func stored(v float)float{return max(ceil(floor(clamp(v,0,1)*4096)/4096*255-.5),0)/255}
func Fragment(position vec4,texCoord vec2,color vec4)vec4{
 p:=position.xy-imageDstOrigin()-vec2(263,0)
 t:=clamp(p.x/558+.00001,0,1)
 mid:=128.0/255
 m:=t*(mid/.36)
 if t>=.36{m=t*((1-mid)/.36)+(mid-.36*((1-mid)/.36))}
 if t>=.72{m=1}
 d:=abs(p-vec2(558,184)*.5)-vec2(558,184)*.5+16
 edge:=length(max(d,0))+min(max(d.x,d.y),0)-16
 coverage:=clamp(.5-edge,0,1)
 m=stored(m*coverage)
 return floor(imageSrc0At(texCoord)*m*255+.5)/255
}`))
		if e != nil {
			t.Fatal(e)
		}
		defer v.stageMask.Dispose()
	}
	ebiten.SetWindowSize(16, 16)
	ebiten.SetWindowDecorated(false)
	hideAutomatedWindow()
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetWindowMousePassthrough(true)
	err = ebiten.RunGameWithOptions(v, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryOpenGL, InitUnfocused: true, SkipTaskbar: true})
	if err != nil {
		t.Fatal(err)
	}
	if v.err != nil {
		t.Fatal(v.err)
	}
	if v.fillImage != nil {
		v.fillImage.Dispose()
	}
	if os.Getenv("RAIN_WAVE_COMPOSITOR_SOURCE") != "" {
		t.Logf("independent_source_composited_rgba exact=%d total=%d", v.compositedExact, v.compositedTotal)
		if v.compositedTotal == 0 || v.compositedExact != v.compositedTotal {
			t.Fail()
		}
		return
	}
	t.Logf("independent_source_native_gpu_rgba exact=%d total=%d combined_exact=%d", v.exact, len(v.cases), v.combined)
	if v.exact != len(v.cases) {
		t.Fail()
	}
	if len(v.cases) == 64 && v.combined != 32 {
		t.Fatalf("combined exact=%d want=32", v.combined)
	}
}

func (v *waveGPUDiagnostic) Layout(int, int) (int, int) { return 16, 16 }
func (v *waveGPUDiagnostic) Update() error {
	if v.index >= len(v.cases) || v.err != nil {
		return ebiten.Termination
	}
	return nil
}
func (v *waveGPUDiagnostic) Draw(*ebiten.Image) {
	if v.index >= len(v.cases) || v.err != nil {
		return
	}
	if os.Getenv("RAIN_WAVE_COMPOSITOR_SOURCE") != "" {
		v.checkCompositedSource()
		v.index = len(v.cases)
		return
	}
	c := v.cases[v.index]
	v.index++
	if os.Getenv("RAIN_WAVE_NATIVE_GEOMETRY") != "" || os.Getenv("RAIN_WAVE_RASTER_BUILDER") != "" {
		inner, outer := waveFillRamps(c.Front, c.W, c.H, c.DPR)
		if c.Mode == "strokepaint" {
			inner, outer = waveStrokeRamps(c.Front, c.W, c.H, c.DPR)
		}
		sx, sy := float32(c.W/420)*float32(c.DPR), float32(c.H/220)*float32(c.DPR)
		_, box := waveFillEdges(c.Front, sx, sy)
		if c.Mode == "strokepaint" {
			_, box = waveStrokeEdges(c.Front, sx, sy)
		}
		c.Inner, c.Outer = make([][2]float32, len(inner)), make([][2]float32, len(outer))
		for i, p := range inner {
			c.Inner[i] = [2]float32{p.x, p.y}
			c.Outer[i] = [2]float32{outer[i].x, outer[i].y}
		}
		c.Triangles = nil
		if box.Dx()*box.Dy() > 256*256 {
			tris, e := waveSweepTriangles(inner)
			if e != nil {
				v.err = e
				return
			}
			for _, q := range tris {
				c.Triangles = append(c.Triangles, [3][2]float32{{q[0].x, q[0].y}, {q[1].x, q[1].y}, {q[2].x, q[2].y}})
			}
		}
	}
	w, h := int(math.Ceil(math.Ceil(c.W/4)*4*c.DPR)), int(math.Ceil(216*c.DPR))
	dst := newRenderSurface(image.Rect(0, 0, w, h))
	defer dst.Dispose()
	bx, bw, lo := float32(136.04151916503906), float32(283.95849609375), float32(23.0/255)
	if c.Front {
		bx, bw, lo = 169.34375, 250.65625, 28.0/255
	}
	sx, sy := float32(c.W/420)*float32(c.DPR), float32(c.H/220)*float32(c.DPR)
	u := float32(1 / float32(math.Sqrt(2)))
	u *= u
	gx, gy, gt := u*(1/bw), u*(1/float32(220)), u*(-bx*(1/bw))
	ix, iy := 1/sx, 1/sy
	hi, dither := float32(5.0/255), float32(1)
	_, bounds := waveFillEdges(c.Front, sx, sy)
	if c.Mode == "strokepaint" {
		lo = 56.0 / 255
		if c.Front {
			lo = 71.0 / 255
		}
		hi, dither, gx, gy, gt = lo, 0, 0, 0, 0
		_, bounds = waveStrokeEdges(c.Front, sx, sy)
	}
	vertices := make([]ebiten.Vertex, 0, len(c.Triangles)*3+len(c.Inner)*6)
	add := func(p [2]float32, coverage float32) {
		// Keep the source GPU's local inverse separate from the gradient.
		lx, ly := float32(p[0]*ix), float32(p[1]*iy)
		x := float32(math.FMA(float64(gy), float64(ly), float64(float32(gx*lx)))) + gt
		vertices = append(vertices, ebiten.Vertex{DstX: p[0], DstY: p[1], ColorR: x, ColorG: coverage, ColorA: 1})
	}
	for _, tri := range c.Triangles {
		for _, p := range tri {
			add(p, 1)
		}
	}
	left, top, right, bottom := c.Inner[0][0], c.Inner[0][1], c.Inner[0][0], c.Inner[0][1]
	for _, p := range c.Inner {
		left, top, right, bottom = min(left, p[0]), min(top, p[1]), max(right, p[0]), max(bottom, p[1])
	}
	horizontal := right-left > bottom-top
	for i := range c.Inner {
		a, b := i, (i+1)%len(c.Inner)
		reverse := c.Outer[a][1] > c.Outer[b][1] || c.Outer[a][1] == c.Outer[b][1] && c.Outer[a][0] > c.Outer[b][0]
		if horizontal {
			reverse = c.Outer[a][0] > c.Outer[b][0] || c.Outer[a][0] == c.Outer[b][0] && c.Outer[a][1] < c.Outer[b][1]
		}
		if reverse {
			a, b = b, a
		}
		add(c.Outer[a], 0)
		add(c.Outer[b], 0)
		add(c.Inner[b], 1)
		add(c.Outer[a], 0)
		add(c.Inner[b], 1)
		add(c.Inner[a], 1)
	}
	indices := make([]uint32, len(vertices))
	for i := range indices {
		indices[i] = uint32(i)
	}
	tileWidth := w + 2
	if c.DPR > 1 {
		tileWidth = int(math.Ceil((float64(w)/2+2)/32)) * 32
	}
	dst.DrawTrianglesShader32(vertices, indices, v.shader, &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Uniforms: map[string]any{"Colors": []float32{lo, hi}, "Dither": dither, "Extent": []float32{float32(math.Ceil(c.W) * c.DPR), float32(math.Floor(c.H) * c.DPR)}, "TileSize": []float32{float32(tileWidth), 256}}})
	if os.Getenv("RAIN_WAVE_TILE_NATIVE") != "" && bounds.Dx()*bounds.Dy() > 256*256 {
		dst.Clear()
		original := append([]ebiten.Vertex(nil), vertices...)
		for oy := 0; oy < h; oy += 254 {
			for ox := 0; ox < w; ox += tileWidth - 2 {
				tile := newRenderSurface(image.Rect(0, 0, tileWidth, 256))
				// SkMatrix::invert rounds the reciprocal before multiplying
				// the inverse translation, unlike direct double division.
				tx, ty := float32(ox)*ix, float32(oy)*iy
				for i, p := range original {
					x, y := p.DstX-float32(ox), p.DstY-float32(oy)
					lx := float32(math.FMA(float64(x), float64(ix), float64(tx)))
					ly := float32(math.FMA(float64(y), float64(iy), float64(ty)))
					vertices[i].DstX, vertices[i].DstY = x, y
					vertices[i].ColorR = float32(math.FMA(float64(gy), float64(ly), float64(float32(gx*lx)))) + gt
				}
				tile.DrawTrianglesShader32(vertices, indices, v.shader, &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Uniforms: map[string]any{"Colors": []float32{lo, hi}, "Dither": dither, "Extent": []float32{float32(math.Ceil(c.W)*c.DPR) - float32(ox), float32(math.Floor(c.H)*c.DPR) - float32(oy)}, "TileSize": []float32{float32(tileWidth), 256}}})
				left, top := 1, 1
				if ox == 0 {
					left = 0
				}
				if oy == 0 {
					top = 0
				}
				src := tile.SubImage(image.Rect(left, top, min(tileWidth-1, w-ox), min(255, h-oy))).(*ebiten.Image)
				op := &ebiten.DrawImageOptions{Blend: ebiten.BlendCopy}
				op.GeoM.Translate(float64(ox+left), float64(oy+top))
				dst.DrawImage(src, op)
				tile.Dispose()
			}
		}
	}
	if bounds.Dx()*bounds.Dy() <= 256*256 {
		edges, _ := waveFillEdges(c.Front, sx, sy)
		if c.Mode == "strokepaint" {
			edges, _ = waveStrokeEdges(c.Front, sx, sy)
		}
		values, mw, mh := waveMSAAEdgeValues(edges, bounds, c.W, c.H, c.DPR)
		alpha := image.NewAlpha(image.Rect(0, 0, mw, mh))
		for y := 0; y < mh; y++ {
			for x := 0; x < mw; x++ {
				clip := min(1, max(0, math.Ceil(c.W)*c.DPR-float64(x))) * min(1, max(0, math.Floor(c.H)*c.DPR-float64(y)))
				if clip > 0 {
					alpha.Pix[y*mw+x] = uint8(math.Round(float64(values[y*mw+x]) * 255 / clip))
				}
			}
		}
		var coverage image.Image = alpha
		if os.Getenv("RAIN_WAVE_NATIVE_GEOMETRY") != "" {
			coverage = waveAtlasScan(edges, bounds, mw, mh)
		}
		mask := ebiten.NewImageFromImage(coverage)
		defer mask.Dispose()
		dst.Clear()
		// DrawAtlasPathOp maps the integer path bounds at its four vertices,
		// then interpolates the lifted gradient in the triangle strip. Mapping
		// each fragment instead changes rounding at a color-store threshold.
		vertices = vertices[:0]
		for _, p := range [][2]float32{{float32(bounds.Min.X), float32(bounds.Min.Y)}, {float32(bounds.Max.X), float32(bounds.Min.Y)}, {float32(bounds.Min.X), float32(bounds.Max.Y)}, {float32(bounds.Max.X), float32(bounds.Max.Y)}} {
			add(p, 1)
			vertices[len(vertices)-1].SrcX = p[0]
			vertices[len(vertices)-1].SrcY = p[1]
		}
		op := &ebiten.DrawTrianglesShaderOptions{Blend: ebiten.BlendCopy, Images: [4]*ebiten.Image{mask}, Uniforms: map[string]any{"Colors": []float32{lo, hi}, "Dither": dither, "Extent": []float32{float32(math.Ceil(c.W) * c.DPR), float32(math.Floor(c.H) * c.DPR)}, "TileSize": []float32{float32(tileWidth), 256}}}
		dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, v.msaaShader, op)
	}
	if os.Getenv("RAIN_WAVE_RASTER_BUILDER") != "" {
		spec := waveRasterSpec{width: c.W, height: c.H, scale: c.DPR, front: c.Front, extent: image.Pt(w, h)}
		for oy := 0; oy < h; oy += 254 {
			for ox := 0; ox < w; ox += tileWidth - 2 {
				spec.tiles = append(spec.tiles, image.Rect(ox, oy, ox+tileWidth, oy+256))
			}
		}
		raster, e := waveRasterPaint(spec, c.Mode == "strokepaint", v.rasterShader)
		if e != nil {
			v.err = e
			return
		}
		defer raster.Dispose()
		dst.Clear()
		dst.DrawImage(raster, &ebiten.DrawImageOptions{Blend: ebiten.BlendCopy})
	}
	bytes := make([]byte, w*h*4)
	dst.ReadPixels(bytes)
	kind := "back"
	if c.Front {
		kind = "front"
	}
	mode := c.Mode
	if mode == "" {
		mode = "fillpaint"
	}
	name := fmt.Sprintf("%s-%s-%g", kind, mode, c.DPR)
	if len(v.cases) >= 32 {
		name = fmt.Sprintf("%g-%s", c.W, name)
	}
	f, err := os.Open(filepath.Join(v.source, name+".png"))
	if err != nil {
		v.err = err
		return
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		v.err = err
		return
	}
	changed := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			n := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			premul := func(q uint8) uint8 { return uint8((uint32(q)*uint32(n.A) + 127) / 255) }
			want := [4]uint8{premul(n.R), premul(n.G), premul(n.B), n.A}
			actual := [4]uint8{bytes[(y*w+x)*4], bytes[(y*w+x)*4+1], bytes[(y*w+x)*4+2], bytes[(y*w+x)*4+3]}
			if actual != want {
				changed++
				if changed <= 3 {
					fmt.Printf("%s (%d,%d) native=%v source=%v\n", name, x, y, actual, want)
				}
			}
		}
	}
	fmt.Printf("%s native_gpu_changed_rgba_pixels=%d\n", name, changed)
	if changed == 0 {
		v.exact++
	}
	if len(v.cases) == 64 {
		if mode == "fillpaint" {
			if v.fillImage != nil {
				v.fillImage.Dispose()
			}
			v.fillImage = newRenderSurface(image.Rect(0, 0, w, h))
			v.fillImage.DrawImage(dst, &ebiten.DrawImageOptions{Blend: ebiten.BlendCopy})
		} else {
			v.fillImage.DrawImage(dst, nil)
			v.fillImage.ReadPixels(bytes)
			combinedName := fmt.Sprintf("%g-%s-paint-%g", c.W, kind, c.DPR)
			f, e := os.Open(filepath.Join(v.source, combinedName+".png"))
			if e != nil {
				v.err = e
				return
			}
			combined, e := png.Decode(f)
			f.Close()
			if e != nil {
				v.err = e
				return
			}
			changed = 0
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					n := color.NRGBAModel.Convert(combined.At(x, y)).(color.NRGBA)
					want := [4]uint8{uint8((uint32(n.R)*uint32(n.A) + 127) / 255), uint8((uint32(n.G)*uint32(n.A) + 127) / 255), uint8((uint32(n.B)*uint32(n.A) + 127) / 255), n.A}
					actual := [4]uint8{bytes[(y*w+x)*4], bytes[(y*w+x)*4+1], bytes[(y*w+x)*4+2], bytes[(y*w+x)*4+3]}
					if want != actual {
						changed++
						if changed <= 3 {
							fmt.Printf("%s (%d,%d) native=%v source=%v\n", combinedName, x, y, actual, want)
						}
					}
				}
			}
			fmt.Printf("%s combined_changed_rgba_pixels=%d\n", combinedName, changed)
			if changed == 0 {
				v.combined++
			}
		}
	}
}

func (v *waveGPUDiagnostic) checkCompositedSource() {
	source := os.Getenv("RAIN_WAVE_COMPOSITOR_SOURCE")
	rasterScale := float64(float32(1.03))
	if os.Getenv("RAIN_WAVE_COMPOSITOR_SCALE") == "1" {
		rasterScale = 1
	}
	var images [4]*ebiten.Image
	for i := 0; i < 2; i++ {
		origin, tileWidth := 128, 576
		if i == 1 {
			origin, tileWidth = 256, 448
		}
		spec := waveRasterSpec{width: 658.75, height: 213.4375, scale: rasterScale, front: i == 1, extent: image.Pt(int(math.Ceil(659*rasterScale)), int(math.Ceil(213*rasterScale))), tiles: []image.Rectangle{image.Rect(origin, 0, origin+tileWidth, 256)}}
		img, e := v.compositorRaster(spec)
		if e != nil {
			v.err = e
			return
		}
		images[i] = img
		defer img.Dispose()
	}
	g := &Game{scale: 1}
	for _, f := range []struct {
		name           string
		clock, opacity float64
	}{{"idle", 0, .48}, {"connecting-a", 0, 1}, {"connecting-b", 1.75, 1}, {"connecting-c", 3.8, 1}} {
		backY := rasterScale
		if os.Getenv("RAIN_WAVE_COMPOSITOR_SCALE") == "1" {
			backY = max(1, float64(heroWaveTransform(f.clock, 7.5, [3]float64{0, -4, 1}, [3]float64{-14, 5, 1.03}, [3]float64{8, -3, .98})[2]))
			images[0].Dispose()
			spec := waveRasterSpec{width: 658.75, height: 213.4375, scale: 1, scaleY: backY, extent: image.Pt(659, int(math.Ceil(213*backY))), tiles: []image.Rectangle{image.Rect(128, 0, 704, 256)}}
			img, e := v.compositorRaster(spec)
			if e != nil {
				v.err = e
				return
			}
			images[0] = img
		}
		if out := os.Getenv("RAIN_WAVE_COMPOSITOR_OUT"); out != "" {
			os.MkdirAll(out, 0700)
			for i := 0; i < 2; i++ {
				img := images[i]
				bounds := img.Bounds()
				pixels := make([]byte, bounds.Dx()*bounds.Dy()*4)
				img.ReadPixels(pixels)
				file, e := os.Create(filepath.Join(out, fmt.Sprintf("texture-%d-%s.png", i, f.name)))
				if e != nil {
					v.err = e
					return
				}
				e = png.Encode(file, &image.RGBA{Pix: pixels, Stride: bounds.Dx() * 4, Rect: bounds})
				file.Close()
				if e != nil {
					v.err = e
					return
				}
			}
		}
		for _, mode := range []string{"wave", "back", "front"} {
			opacity := f.opacity
			if os.Getenv("RAIN_WAVE_OPACITY_BYTE") != "" {
				opacity = math.Floor(opacity*255+.5) / 255
			}
			u := heroWaveUniforms(821, 184, 1, f.clock, opacity)
			if os.Getenv("RAIN_WAVE_FRONT_ORIGIN") != "" {
				tr := u["FrontTransform"].([]float32)
				tx, ty := diagnosticWaveOrigin(tr)
				u["FrontOrigin"] = []float32{tx - 225, ty - 58}
			}
			u["BackRaster"], u["FrontRaster"] = []float32{float32(rasterScale), float32(backY)}, []float32{float32(rasterScale), float32(rasterScale)}
			if os.Getenv("RAIN_WAVE_UNMASKED") != "" {
				u["MaskStage"] = []float32{263, 558}
			}
			if mode == "back" {
				u["LayerOpacity"] = []float32{float32(opacity), 0}
			}
			if mode == "front" {
				u["LayerOpacity"] = []float32{0, float32(opacity)}
			}
			dst := newRenderSurface(image.Rect(0, 0, 821, 184))
			g.quad(dst, rect{0, 0, 821, 184}, v.compositor, images, u)
			if os.Getenv("RAIN_WAVE_BACK_VERTEX") != "" {
				dst.Clear()
				vertices := sourceWaveQuad(u["BackTransform"].([]float32), []float32{float32(rasterScale), float32(backY)}, image.Rect(128, 0, 704, 256))
				dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, v.compositor, &ebiten.DrawTrianglesShaderOptions{Images: images, Uniforms: u})
			}
			if v.textureQuad != nil {
				dst.Clear()
				for i := 0; i < 2; i++ {
					if mode == "back" && i == 1 || mode == "front" && i == 0 {
						continue
					}
					transform := u["BackTransform"].([]float32)
					raster := []float32{float32(rasterScale), float32(backY)}
					tile := image.Rect(128, 0, 704, 256)
					if i == 1 {
						transform = u["FrontTransform"].([]float32)
						raster = []float32{float32(rasterScale), float32(rasterScale)}
						tile = image.Rect(256, 0, 704, 256)
					}
					v.drawSourceQuad(dst, images[i], transform, raster, tile, float32(opacity))
				}
				if os.Getenv("RAIN_WAVE_UNMASKED") == "" {
					masked := newRenderSurface(dst.Bounds())
					masked.DrawRectShader(821, 184, v.stageMask, &ebiten.DrawRectShaderOptions{Blend: ebiten.BlendCopy, Images: [4]*ebiten.Image{dst}})
					dst.Dispose()
					dst = masked
				}
			}
			pixels := make([]byte, 821*184*4)
			dst.ReadPixels(pixels)
			dst.Dispose()
			name := mode + "-" + f.name
			if os.Getenv("RAIN_WAVE_UNMASKED") != "" {
				name = "unmasked-" + name
			}
			if out := os.Getenv("RAIN_WAVE_COMPOSITOR_OUT"); out != "" {
				if e := os.MkdirAll(out, 0700); e != nil {
					v.err = e
					return
				}
				f, e := os.Create(filepath.Join(out, name+".png"))
				if e != nil {
					v.err = e
					return
				}
				e = png.Encode(f, &image.RGBA{Pix: pixels, Stride: 821 * 4, Rect: image.Rect(0, 0, 821, 184)})
				f.Close()
				if e != nil {
					v.err = e
					return
				}
			}
			refName := name
			if strings.HasPrefix(refName, "unmasked-wave-") {
				refName = strings.Replace(refName, "unmasked-wave-", "unmasked-", 1)
			}
			file, e := os.Open(filepath.Join(source, refName+".png"))
			if e != nil {
				v.err = e
				return
			}
			ref, e := png.Decode(file)
			file.Close()
			if e != nil {
				v.err = e
				return
			}
			changed, maxError := 0, 0
			for y := 0; y < 184; y++ {
				for x := 0; x < 821; x++ {
					n := color.NRGBAModel.Convert(ref.At(x, y)).(color.NRGBA)
					want := [4]uint8{uint8((uint32(n.R)*uint32(n.A) + 127) / 255), uint8((uint32(n.G)*uint32(n.A) + 127) / 255), uint8((uint32(n.B)*uint32(n.A) + 127) / 255), n.A}
					different := false
					for k, b := range want {
						delta := int(pixels[(y*821+x)*4+k]) - int(b)
						if delta < 0 {
							delta = -delta
						}
						maxError = max(maxError, delta)
						different = different || delta != 0
					}
					if different {
						changed++
					}
				}
			}
			fmt.Printf("composited %s changed_rgba_pixels=%d max_error=%d\n", name, changed, maxError)
			v.compositedTotal++
			if changed > 0 {
				v.err = fmt.Errorf("complete wave compositor differs; latest %s", name)
			} else {
				v.compositedExact++
			}
		}
	}
}

func (v *waveGPUDiagnostic) compositorRaster(spec waveRasterSpec) (*ebiten.Image, error) {
	if mode := os.Getenv("RAIN_WAVE_LAYER_PAINT"); mode == "fill" || mode == "stroke" {
		return waveRasterPaint(spec, mode == "stroke", v.rasterShader)
	}
	return waveRasterImage(spec, v.rasterShader)
}

func (v *waveGPUDiagnostic) drawSourceQuad(dst, src *ebiten.Image, transform, raster []float32, tile image.Rectangle, opacity float32) {
	vertices := sourceWaveQuad(transform, raster, tile)
	even := float32(0)
	if os.Getenv("RAIN_WAVE_SAMPLE_EVEN") != "" {
		even = 1
	}
	masked := float32(1)
	if os.Getenv("RAIN_WAVE_UNMASKED") != "" {
		masked = 0
	}
	dst.DrawTrianglesShader32(vertices, []uint32{0, 1, 2, 2, 1, 3}, v.textureQuad, &ebiten.DrawTrianglesShaderOptions{Images: [4]*ebiten.Image{src}, Uniforms: map[string]any{"TileOrigin": []float32{float32(tile.Min.X), float32(tile.Min.Y)}, "TileSize": []float32{float32(tile.Dx()), float32(tile.Dy())}, "Opacity": opacity, "Even": even, "Masked": masked}})
}

func sourceWaveQuad(transform, raster []float32, tile image.Rectangle) []ebiten.Vertex {
	// LayerImpl::GetScaledDrawTransform and TilingCoverageIterator map an
	// integer coverage rect to a cropped source tile before Skia normalizes
	// its coordinates at the quad vertices. This is diagnostic only.
	s := max(raster[0], raster[1])
	inv := 1 / s
	scx, scy := raster[0]*inv, raster[1]*inv
	tx, ty := diagnosticWaveOrigin(transform)
	// Original wave stage clips the content to this visible layer rectangle.
	lx := math.Floor((487 - float64(tx)))
	ly := math.Floor((58 - float64(ty)) / float64(transform[2]))
	rx := math.Ceil((1046 - float64(tx)))
	by := math.Ceil((242 - float64(ty)) / float64(transform[2]))
	lx, ly, rx, by = max(0, lx), max(0, ly), min(659, rx), min(213, by)
	offx, offy := float32(math.Floor(lx*float64(s))), float32(math.Floor(ly*float64(s)))
	left, top := float32(math.Floor(float64(tile.Min.X)*float64(s/raster[0]))), float32(0)
	right, bottom := float32(math.Ceil(659*float64(s))), float32(math.Ceil(213*float64(s)))
	left, top = max(left, offx), max(top, offy)
	right, bottom = min(right, float32(math.Ceil(rx*float64(s)))), min(bottom, float32(math.Ceil(by*float64(s))))
	sx, sy := float32(inv), float32(float64(transform[2])*float64(inv))
	dx := float32(float64(tx)+float64(offx)*float64(inv)) - 225
	dy := float32(float64(ty)+float64(offy)*float64(transform[2])*float64(inv)) - 58
	vertices := make([]ebiten.Vertex, 0, 4)
	for _, p := range [][2]float32{{left, top}, {left, bottom}, {right, top}, {right, bottom}} {
		x, y := float32(math.FMA(float64(p[0]-offx), float64(sx), float64(dx))), float32(math.FMA(float64(p[1]-offy), float64(sy), float64(dy)))
		u, w := float32(p[0]*scx)-float32(tile.Min.X), float32(p[1]*scy)-float32(tile.Min.Y)
		vertices = append(vertices, ebiten.Vertex{DstX: x, DstY: y, Custom0: u * (1 / float32(tile.Dx())), Custom1: w * (1 / float32(tile.Dy())), ColorA: 1})
	}
	if os.Getenv("RAIN_WAVE_QUAD_SCISSOR") != "" {
		// DrawQuadParams::ApplyScissor clips in local space; the source rect
		// then follows MathUtil::ScaleRectProportional, before normalization.
		gl, gt, gr, gb := left-offx, top-offy, right-offx, bottom-offy
		vl, vt := max(gl, float32((263-float64(dx))/float64(sx))), max(gt, float32(-float64(dy)/float64(sy)))
		vr, vb := min(gr, float32((821-float64(dx))/float64(sx))), min(gb, float32((184-float64(dy))/float64(sy)))
		ul, ut := left*scx-float32(tile.Min.X), top*scy-float32(tile.Min.Y)
		uw, uh := (right-left)*scx, (bottom-top)*scy
		kx, ky := (gr-gl)/uw, (gb-gt)/uh
		u0, v0 := ul+(vl-gl)/kx, ut+(vt-gt)/ky
		uw -= ((vl-gl)/kx + (gr-vr)/kx)
		uh -= ((vt-gt)/ky + (gb-vb)/ky)
		for i, p := range [][4]float32{{vl, vt, u0, v0}, {vl, vb, u0, v0 + uh}, {vr, vt, u0 + uw, v0}, {vr, vb, u0 + uw, v0 + uh}} {
			vertices[i].DstX = float32(math.FMA(float64(p[0]), float64(sx), float64(dx)))
			vertices[i].DstY = float32(math.FMA(float64(p[1]), float64(sy), float64(dy)))
			vertices[i].Custom0 = p[2] * (1 / float32(tile.Dx()))
			vertices[i].Custom1 = p[3] * (1 / float32(tile.Dy()))
		}
	}
	return vertices
}

// TransformTree::UpdateLocalTransform translates by post_translation+origin,
// concatenates the float local transform, then translates by -origin.
// AxisTransform2d stores each vector multiply/add in float, before the parent
// screen translation is concatenated. Do not collapse to a double expression.
func diagnosticWaveOrigin(transform []float32) (float32, float32) {
	x := float32(329.375) + transform[0]
	x += float32(-329.375)
	y := float32(106.71875) + transform[1]
	y += float32(float32(-106.71875) * transform[2])
	return x + 410, y + 43
}
