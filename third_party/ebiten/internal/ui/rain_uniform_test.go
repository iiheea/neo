package ui

import (
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
)

// Independent original reflection conversion, including its float32 ->
// float64 -> float32 round trip for infinities, signed zero and NaN payloads.
func originalFloatBits(value any) uint32 {
	return math.Float32bits(float32(reflect.ValueOf(value).Float()))
}

func TestRainFloatUniformsMatchOriginalConversion(t *testing.T) {
	shader := &Shader{uniformNames: []string{"Scalar", "Vector", "Missing"}, uniformTypes: []shaderir.Type{{Main: shaderir.Float}, {Main: shaderir.Mat4}, {Main: shaderir.Vec2}}, uniformDwordCount: 19}
	values := make([]float32, 16)
	params := map[string]any{"Scalar": values[:1], "Vector": values, "Unused": "ignored"}
	got, want := make([]uint32, 0, 20), make([]uint32, 20)
	want[0] = 0x12ab34cd
	random := rand.New(rand.NewPCG(82761, 154732))
	for i := range 5000 {
		for j := range values {
			bits := random.Uint32()
			if i == 0 {
				bits = []uint32{0, 0x80000000, 0x7f800000, 0xff800000, 0x7fc00001, 0x7f800001, 0xffffffff, 0xff800001}[j%8]
			}
			values[j] = math.Float32frombits(bits)
			want[j+2] = originalFloatBits(values[j])
		}
		want[1] = want[2]
		for _, scalar := range []any{values[0], values[:1]} {
			params["Scalar"] = scalar
			got = shader.AppendUniforms(append(got[:0], want[0]), params)
			if !slices.Equal(got, want) {
				t.Fatalf("iteration %d (%T): %x != %x", i, scalar, got, want)
			}
		}
	}
	if allocations := testing.AllocsPerRun(500, func() { got = shader.AppendUniforms(got[:0], params) }); allocations != 0 {
		t.Fatalf("reused parameter encoding allocates: %v", allocations)
	}
	// The returned buffer owns its values; later mutations of caller storage
	// must not change a queued snapshot.
	before := slices.Clone(got)
	clear(values)
	if !slices.Equal(got, before) {
		t.Fatal("encoded parameters alias caller storage")
	}
}

func TestRainUniformGenericFallbackAndSizeErrors(t *testing.T) {
	type namedFloat float32
	type namedFloats []float32
	shader := &Shader{uniformNames: []string{"Value"}, uniformTypes: []shaderir.Type{{Main: shaderir.Float}}, uniformDwordCount: 1}
	for _, value := range []any{true, false, int(-12), uint16(513), float64(.125), namedFloat(.75), namedFloats{.625}, [1]float32{.5}} {
		v := reflect.ValueOf(value)
		if v.Kind() == reflect.Array || v.Kind() == reflect.Slice {
			v = v.Index(0)
		}
		var want uint32
		switch v.Kind() {
		case reflect.Bool:
			if v.Bool() {
				want = 1
			}
		case reflect.Int:
			want = uint32(v.Int())
		case reflect.Uint16:
			want = uint32(v.Uint())
		default:
			want = math.Float32bits(float32(v.Float()))
		}
		if got := shader.AppendUniforms(nil, map[string]any{"Value": value}); len(got) != 1 || got[0] != want {
			t.Fatalf("fallback %T: %x != %x", value, got, want)
		}
	}
	for _, value := range []any{[]float32{}, []float32{1, 2}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("incorrect vector length accepted: %v", value)
				}
			}()
			shader.AppendUniforms(nil, map[string]any{"Value": value})
		}()
	}
	shader.uniformTypes[0], shader.uniformDwordCount = shaderir.Type{Main: shaderir.Vec2}, 2
	defer func() {
		if recover() == nil {
			t.Error("scalar accepted for a vector uniform")
		}
	}()
	shader.AppendUniforms(nil, map[string]any{"Value": float32(1)})
}

func BenchmarkRainUniformEncoding(b *testing.B) {
	shader := &Shader{uniformNames: []string{"Size", "Radius", "BorderWidth", "Tint", "Border"}, uniformTypes: []shaderir.Type{{Main: shaderir.Vec2}, {Main: shaderir.Float}, {Main: shaderir.Float}, {Main: shaderir.Vec4}, {Main: shaderir.Vec4}}, uniformDwordCount: 12}
	params := map[string]any{"Size": []float32{248, 172}, "Radius": []float32{25}, "BorderWidth": []float32{1.5}, "Tint": []float32{.1, .2, .3, .4}, "Border": []float32{.5, .6, .7, .8}}
	buffer := make([]uint32, 0, 12)
	b.ReportAllocs()
	for b.Loop() {
		buffer = shader.AppendUniforms(buffer[:0], params)
	}
}
