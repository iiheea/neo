package graphicscommand

import (
	"image"
	"math"
	"slices"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/debug"
	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
)

func TestRainExecutedCommandReleasesOnlyCompletedReferences(t *testing.T) {
	vertices, uniforms := []float32{1, 2, 3, 4}, []uint32{5, 6, 7}
	regions := []graphicsdriver.DstRegion{{Region: image.Rect(1, 2, 3, 4), IndexCount: 6}}
	c := &drawTrianglesCommand{dst: new(Image), numVertexFloats: len(vertices), uniforms: uniforms, shader: new(Shader), dstRegions: regions, firstCaller: "callsite"}
	for i := range graphics.ShaderSrcImageCount {
		c.srcs[i] = new(Image)
	}
	var pool drawTrianglesCommandPool
	pool.put(c)
	if c.dst != nil || c.shader != nil || c.numVertexFloats != 0 || c.uniforms != nil || c.firstCaller != "" {
		t.Fatal("completed command retained an image, shader, vertex or uniform owner")
	}
	for _, src := range c.srcs {
		if src != nil {
			t.Fatal("completed command retained a source owner")
		}
	}
	if len(c.dstRegions) != 1 || &c.dstRegions[0] != &regions[0] || c.dstRegions[0].IndexCount != 6 {
		t.Fatal("reusable numeric region storage was discarded")
	}
	if vertices[0] != 1 || vertices[3] != 4 || uniforms[0] != 5 || uniforms[2] != 7 {
		t.Fatal("pool release mutated shared command contents")
	}
	if got := pool.get(); got != c || len(pool.pool) != 0 {
		t.Fatal("completed command object was not reused")
	}
	for range 1030 {
		pool.put(&drawTrianglesCommand{dst: new(Image), shader: new(Shader), numVertexFloats: len(vertices), uniforms: uniforms})
	}
	if len(pool.pool) != 1024 {
		t.Fatal("original command pool bound changed")
	}
}

func TestRainCommandQueueShrinksOnlyCapacityAboveRecentPeak(t *testing.T) {
	large := make([]float32, 0, 1<<20)
	trimmed, released := trimCommandBuffer(large, 1<<17)
	if cap(trimmed) != 1<<17 || len(trimmed) != 0 {
		t.Fatalf("trimmed capacity = %d, want %d", cap(trimmed), 1<<17)
	}
	if want := uint64((1<<20 - 1<<17) * 4); released != want {
		t.Fatalf("released bytes = %d, want %d", released, want)
	}

	active := make([]uint32, 0, 1<<16)
	unchanged, released := trimCommandBuffer(active, 1<<15)
	if cap(unchanged) != cap(active) || released != 0 {
		t.Fatalf("small capacity was needlessly replaced: cap=%d released=%d", cap(unchanged), released)
	}

	full := make([]uint32, 0, 1<<16)
	unchanged, released = trimCommandBuffer(full, 1<<16)
	if cap(unchanged) != cap(full) || released != 0 {
		t.Fatalf("capacity matching demand was replaced: cap=%d released=%d", cap(unchanged), released)
	}
}

func TestRainCommandQueueWaitsForFullRetentionWindow(t *testing.T) {
	q := &commandQueue{vertices: make([]float32, 0, 1<<20)}
	before := commandQueueBytesReleased.Load()
	for range commandQueueBufferRetentionFrames - 1 {
		q.observeCommandBufferDemand(1<<17, 0, 0, true)
	}
	if cap(q.vertices) != 1<<20 || commandQueueBytesReleased.Load() != before {
		t.Fatal("queue released a large buffer before a full stable-demand window")
	}
	q.observeCommandBufferDemand(1<<17, 0, 0, true)
	if cap(q.vertices) != 1<<17 {
		t.Fatalf("queue kept %d vertex floats, want %d after sustained lower demand", cap(q.vertices), 1<<17)
	}
	if q.bufferRetentionFrames != 0 || q.peakVertexFloats != 0 {
		t.Fatal("completed retention window did not reset its history")
	}
}

// One queue may see a chart only once in a five-page navigation cycle. A
// periodic real demand spike must not be treated as permanently idle storage.
func TestRainCommandQueueReusesPeriodicChartDemandThenReleasesIdleCapacity(t *testing.T) {
	const high, low = 1 << 20, 1 << 16
	q := &commandQueue{vertices: make([]float32, 0, high)}
	before := commandQueueBytesReleased.Load()
	for frame := range 1800 {
		demand := low
		if frame%150 == 0 {
			demand = high
		}
		q.observeCommandBufferDemand(demand, 0, 0, true)
		if cap(q.vertices) != high || commandQueueBytesReleased.Load() != before {
			t.Fatalf("periodic chart storage discarded at completed queue frame %d", frame)
		}
	}
	for range 2 * commandQueueBufferRetentionFrames {
		q.observeCommandBufferDemand(low, 0, 0, true)
	}
	if cap(q.vertices) != low {
		t.Fatalf("idle capacity retained: %d, want %d", cap(q.vertices), low)
	}
	if commandQueueBytesReleased.Load()-before != uint64((high-low)*4) {
		t.Fatal("idle capacity release accounting changed")
	}
}

type rainDemandGraphics struct{ graphicsdriver.Graphics }

func (rainDemandGraphics) Begin() error                       { return nil }
func (rainDemandGraphics) End(graphicsdriver.FlushMode) error { return nil }

type rainDemandCommand struct{}

func (rainDemandCommand) Exec(*commandQueue, graphicsdriver.Graphics, int) error { return nil }
func (rainDemandCommand) String() string                                         { return "demand-check" }
func (rainDemandCommand) NeedsSync() bool                                        { return false }

func TestRainIntermediateFlushPreservesDemandUntilCompleteWindow(t *testing.T) {
	q := &commandQueue{
		vertices:      make([]float32, 1<<18, 1<<20),
		indices:       make([]uint32, 1<<17, 1<<19),
		uint32sBuffer: uint32sBuffer{buf: make([]uint32, 1<<16, 1<<19)},
		commands:      []command{rainDemandCommand{}},
	}
	finalized := false
	q.finalizers = []func(){func() { finalized = true }}
	driver := rainDemandGraphics{}
	if err := q.flush(driver, graphicsdriver.FlushModeIntermediate, debug.SwitchFrameLogger()); err != nil {
		t.Fatal(err)
	}
	if finalized || q.bufferRetentionFrames != 0 || q.peakVertexFloats != 1<<18 || q.peakIndices != 1<<17 || q.peakUniformWords != 1<<16 {
		t.Fatal("intermediate flush lost demand or completed the frame early")
	}
	for range commandQueueBufferRetentionFrames {
		if err := q.flush(driver, graphicsdriver.FlushModeEndFrame, debug.SwitchFrameLogger()); err != nil {
			t.Fatal(err)
		}
	}
	if !finalized || cap(q.vertices) != 1<<18 || cap(q.indices) != 1<<17 || cap(q.uint32sBuffer.buf) != 1<<16 {
		t.Fatalf("full retention window did not preserve its intermediate peak: %d/%d/%d", cap(q.vertices), cap(q.indices), cap(q.uint32sBuffer.buf))
	}
}

func BenchmarkRainMergedDrawUniformStorage(b *testing.B) {
	ir, err := graphics.CompileShader([]byte(`//kage:unit pixels
package main
var Tint float
func Fragment(position vec4, source vec2, color vec4) vec4 { return color * Tint }
`))
	if err != nil {
		b.Fatal(err)
	}
	shader := &Shader{ir: ir}
	dst := &Image{width: 64, height: 64}
	vertices := make([]float32, 3*graphics.VertexFloatCount)
	indices := []uint32{0, 1, 2}
	uniforms := []uint32{math.Float32bits(.25)}
	var q commandQueue
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for range 1024 {
			q.EnqueueDrawTrianglesCommand(dst, [graphics.ShaderSrcImageCount]*Image{}, vertices, indices, graphicsdriver.Blend{}, image.Rect(0, 0, 64, 64), [graphics.ShaderSrcImageCount]image.Rectangle{}, shader, uniforms)
		}
		for i, c := range q.commands {
			q.drawTrianglesCommandPool.put(c.(*drawTrianglesCommand))
			q.commands[i] = nil
		}
		q.commands = q.commands[:0]
		q.vertices, q.indices = q.vertices[:0], q.indices[:0]
		q.tmpNumVertexFloats = 0
		q.uint32sBuffer.reset()
	}
	b.ReportMetric(float64(cap(q.uint32sBuffer.buf)*4), "uniform-retained-B")
}

// Exercise the actual enqueue/merge path, including a grow that leaves the
// preceding command's uniform slice in an older allocation. Reusing the newest
// discarded slice must never overwrite parameters owned by another command.
func TestRainMergedDrawsReuseOnlyDiscardedUniformStorage(t *testing.T) {
	ir, err := graphics.CompileShader([]byte(`//kage:unit pixels
package main
var Tint float
func Fragment(position vec4, source vec2, color vec4) vec4 { return color * Tint }
`))
	if err != nil {
		t.Fatal(err)
	}
	shader := &Shader{ir: ir}
	dst := &Image{width: 64, height: 64}
	vertices := make([]float32, 3*graphics.VertexFloatCount)
	indices := []uint32{0, 1, 2}
	var q commandQueue
	enqueue := func(tint float32) {
		q.EnqueueDrawTrianglesCommand(dst, [graphics.ShaderSrcImageCount]*Image{}, vertices, indices, graphicsdriver.Blend{}, image.Rect(0, 0, 64, 64), [graphics.ShaderSrcImageCount]image.Rectangle{}, shader, []uint32{math.Float32bits(tint)})
	}
	enqueue(.25)
	first := q.commands[0].(*drawTrianglesCommand)
	firstUniforms := slices.Clone(first.uniforms)
	for range 1024 {
		enqueue(.25)
	}
	if len(q.commands) != 1 || first.numIndices() != 3*1025 {
		t.Fatal("identical draws did not merge into the original command")
	}
	words := graphics.PreservedUniformDwordCount + 1
	if len(q.uint32sBuffer.buf) > words || cap(q.uint32sBuffer.buf) > roundUpPower2(2*words) {
		t.Fatalf("merged draws kept redundant uniform copies: len=%d cap=%d", len(q.uint32sBuffer.buf), cap(q.uint32sBuffer.buf))
	}
	enqueue(.75)
	if len(q.commands) != 2 {
		t.Fatal("different uniforms were incorrectly merged")
	}
	second := q.commands[1].(*drawTrianglesCommand)
	secondUniforms := slices.Clone(second.uniforms)
	for range 1024 {
		enqueue(.75)
	}
	enqueue(.5)
	if len(q.commands) != 3 || !slices.Equal(first.uniforms, firstUniforms) || !slices.Equal(second.uniforms, secondUniforms) {
		t.Fatal("reusing discarded parameters overwrote a retained command")
	}
	if got := q.commands[2].(*drawTrianglesCommand).uniforms[graphics.PreservedUniformDwordCount]; got != math.Float32bits(.5) {
		t.Fatal("later draw lost its distinct uniforms")
	}
}

// Queue growth must preserve each command's submission range, including a
// merged draw that spans multiple old capacities and a later distinct draw.
func TestRainQueuedVertexCountsPreserveGrowthAndMerge(t *testing.T) {
	ir, err := graphics.CompileShader([]byte(`//kage:unit pixels
package main
var Tint float
func Fragment(position vec4, source vec2, color vec4) vec4 { return color * Tint }
`))
	if err != nil {
		t.Fatal(err)
	}
	shader := &Shader{ir: ir}
	dst := &Image{width: 64, height: 64}
	var q commandQueue
	var wantVertices []float32
	var wantIndices []uint32
	groups := []struct {
		tint   float32
		counts []int
	}{{.25, []int{3, 3000, 9, 6000}}, {.75, []int{6, 9000}}, {.5, []int{3}}}
	offset := uint32(0)
	for groupIndex, group := range groups {
		floats, indices := 0, 0
		for _, count := range group.counts {
			vertices := make([]float32, count*graphics.VertexFloatCount)
			for i := range vertices {
				vertices[i] = float32(len(wantVertices)+i) * .25
			}
			localIndices := make([]uint32, count)
			for i := range localIndices {
				localIndices[i] = uint32(i)
				wantIndices = append(wantIndices, offset+uint32(i))
			}
			wantVertices = append(wantVertices, vertices...)
			q.EnqueueDrawTrianglesCommand(dst, [graphics.ShaderSrcImageCount]*Image{}, vertices, localIndices, graphicsdriver.Blend{}, image.Rect(0, 0, 64, 64), [graphics.ShaderSrcImageCount]image.Rectangle{}, shader, []uint32{math.Float32bits(group.tint)})
			floats += len(vertices)
			indices += len(localIndices)
			offset += uint32(count)
			clear(vertices)
			clear(localIndices) // queued data owns its copies
		}
		if len(q.commands) != groupIndex+1 {
			t.Fatal("merge boundaries changed")
		}
		c := q.commands[groupIndex].(*drawTrianglesCommand)
		if c.numVertices() != floats || c.numIndices() != indices {
			t.Fatalf("submission range changed: floats=%d indices=%d", c.numVertices(), c.numIndices())
		}
	}
	if !slices.Equal(q.vertices, wantVertices) || !slices.Equal(q.indices, wantIndices) {
		t.Fatal("growth or later merges changed queued vertex/index bytes")
	}
}

func TestRainCommandBufferGrowthPreservesBytesAndAliasing(t *testing.T) {
	var buffer []uint32
	if got := appendCommandBuffer(buffer, nil); got != nil {
		t.Fatal("empty demand allocated storage")
	}
	buffer = appendCommandBuffer(buffer, []uint32{1, 2, 3})
	if cap(buffer) != 4 || !slices.Equal(buffer, []uint32{1, 2, 3}) {
		t.Fatal("first growth changed contents or capacity")
	}
	start := &buffer[0]
	buffer = appendCommandBuffer(buffer, []uint32{4})
	if &buffer[0] != start {
		t.Fatal("existing sufficient capacity was replaced")
	}
	// The source may alias the old buffer: both the copied prefix and tail
	// must survive allocation of the new backing store.
	old := buffer
	buffer = appendCommandBuffer(buffer, buffer)
	if cap(buffer) != 8 || !slices.Equal(buffer, []uint32{1, 2, 3, 4, 1, 2, 3, 4}) || !slices.Equal(old, []uint32{1, 2, 3, 4}) {
		t.Fatal("aliased growth changed queued bytes")
	}
}
