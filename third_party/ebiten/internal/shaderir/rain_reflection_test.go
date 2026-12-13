package shaderir_test

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/graphics"
)

func TestRainUniformReflectionKeepsExactFilterWithoutCompilerGraph(t *testing.T) {
	p, err := graphics.CompileShader([]byte(`//kage:unit pixels
package main
var Used [3]vec4
var Ignored mat4
var Flag bool
func helper(color vec4) vec4 { return color * Used[1] }
func Fragment(position vec4, source vec2, color vec4) vec4 {
 if Flag { return helper(color) + imageSrc0At(source) }
 return helper(color)
}
`))
	if err != nil {
		t.Fatal(err)
	}
	compiled := p.UniformReflection()
	if compiled == p || !compiled.ReflectionOnly() || p.ReflectionOnly() || len(compiled.Funcs) != 0 || compiled.VertexFunc.Block != nil || compiled.FragmentFunc.Block != nil {
		t.Fatal("reflection retained code or changed the original program")
	}
	if p.VertexFunc.Block == nil || p.FragmentFunc.Block == nil || len(p.Funcs) == 0 {
		t.Fatal("original program lost compiler data")
	}
	if !reflect.DeepEqual(p.Uniforms, compiled.Uniforms) || !slices.Equal(p.UniformNames, compiled.UniformNames) || p.SourceID != compiled.SourceID || !slices.Equal(p.FragmentSource, compiled.FragmentSource) {
		t.Fatal("parameter layout or source identity changed")
	}
	count := 0
	for _, typ := range p.Uniforms {
		count += typ.DwordCount()
	}
	random := rand.New(rand.NewPCG(17, 29))
	for range 1000 {
		a := make([]uint32, count)
		for i := range a {
			a[i] = random.Uint32()
		}
		b := slices.Clone(a)
		p.FilterUniformVariables(a)
		compiled.FilterUniformVariables(b)
		if !slices.Equal(a, b) {
			t.Fatal("reflection changed unused-uniform filtering")
		}
	}
}
