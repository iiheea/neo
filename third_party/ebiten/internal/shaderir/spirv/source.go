// Package spirv emits Vulkan-compatible GLSL 450 from the engine's Kage IR.
// GLSL is a source language here; the renderer consumes compiled SPIR-V through
// native Vulkan. There is no OpenGL context or OpenGL call in this package.
package spirv

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir/glsl"
)

type Uniform struct {
	Index  int    `json:"index"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Offset int    `json:"offset_bytes"`
	Size   int    `json:"size_bytes"`
}
type Source struct {
	Vertex             string    `json:"-"`
	Fragment           string    `json:"-"`
	Uniforms           []Uniform `json:"uniforms"`
	UniformBufferBytes int       `json:"uniform_buffer_bytes"`
	SamplerCount       int       `json:"sampler_count"`
}

func align(n, a int) int { return (n + a - 1) / a * a }
func layout(t shaderir.Type) (alignment, size int, err error) {
	switch t.Main {
	case shaderir.Bool, shaderir.Int, shaderir.Float:
		return 4, 4, nil
	case shaderir.Vec2, shaderir.IVec2:
		return 8, 8, nil
	case shaderir.Vec3, shaderir.IVec3:
		return 16, 12, nil
	case shaderir.Vec4, shaderir.IVec4:
		return 16, 16, nil
	case shaderir.Mat2:
		return 16, 32, nil
	case shaderir.Mat3:
		return 16, 48, nil
	case shaderir.Mat4:
		return 16, 64, nil
	case shaderir.Array:
		if len(t.Sub) != 1 || t.Length <= 0 {
			return 0, 0, fmt.Errorf("invalid uniform array")
		}
		a, s, e := layout(t.Sub[0])
		if e != nil {
			return 0, 0, e
		}
		a = align(a, 16)
		return a, align(s, a) * t.Length, nil
	case shaderir.Struct:
		a, s := 16, 0
		for _, member := range t.Sub {
			ma, ms, e := layout(member)
			if e != nil {
				return 0, 0, e
			}
			a = max(a, ma)
			s = align(s, ma) + ms
		}
		a = align(a, 16)
		return a, align(s, a), nil
	default:
		return 0, 0, fmt.Errorf("unsupported Vulkan uniform type %s", t.String())
	}
}

var uniformRE = regexp.MustCompile(`^uniform (.+) U([0-9]+)(\[[0-9]+\])?;$`)
var samplerRE = regexp.MustCompile(`^uniform sampler2D T([0-9]+);$`)
var varyingRE = regexp.MustCompile(`^(in|out) (.+) ([AV])([0-9]+);$`)

func Compile(p *shaderir.Program) (Source, error) {
	result := Source{SamplerCount: p.TextureCount}
	offset := 0
	for i, t := range p.Uniforms {
		a, size, err := layout(t)
		if err != nil {
			return Source{}, err
		}
		offset = align(offset, a)
		name := ""
		if i < len(p.UniformNames) {
			name = p.UniformNames[i]
		}
		result.Uniforms = append(result.Uniforms, Uniform{Index: i, Name: name, Type: t.String(), Offset: offset, Size: size})
		offset += size
	}
	result.UniformBufferBytes = align(offset, 16)
	vertex, fragment := glsl.Compile(p, glsl.GLSLVersionDefault)
	transform := func(source string) (string, error) {
		if strings.Count(source, "#version 150") != 1 {
			return "", fmt.Errorf("expected a single generated GLSL version")
		}
		source = strings.Replace(source, "#version 150", "#version 450", 1)
		lines := strings.Split(source, "\n")
		declarations := []string{}
		insertion := -1
		for i, line := range lines {
			if m := uniformRE.FindStringSubmatch(line); m != nil {
				index, _ := strconv.Atoi(m[2])
				if index >= len(result.Uniforms) {
					return "", fmt.Errorf("uniform declaration out of range")
				}
				if insertion < 0 {
					insertion = i
				}
				declarations = append(declarations, fmt.Sprintf("    layout(offset = %d) %s U%s%s;", result.Uniforms[index].Offset, m[1], m[2], m[3]))
				lines[i] = ""
			} else if m := samplerRE.FindStringSubmatch(line); m != nil {
				index, _ := strconv.Atoi(m[1])
				lines[i] = fmt.Sprintf("layout(set = 0, binding = %d) uniform sampler2D T%d;", index+1, index)
			} else if m := varyingRE.FindStringSubmatch(line); m != nil {
				lines[i] = fmt.Sprintf("layout(location = %s) %s %s %s%s;", m[4], m[1], m[2], m[3], m[4])
			} else if line == "out vec4 fragColor;" {
				lines[i] = "layout(location = 0) out vec4 fragColor;"
			}
		}
		if len(declarations) != len(result.Uniforms) {
			return "", fmt.Errorf("incomplete generated uniform declarations")
		}
		if insertion >= 0 {
			lines[insertion] = "layout(set = 0, binding = 0, std140) uniform RainUniforms {\n" + strings.Join(declarations, "\n") + "\n};"
		}
		return strings.Join(lines, "\n"), nil
	}
	var err error
	if result.Vertex, err = transform(vertex); err != nil {
		return Source{}, err
	}
	if result.Fragment, err = transform(fragment); err != nil {
		return Source{}, err
	}
	return result, nil
}
