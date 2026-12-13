// Command kagespirv builds project and engine shaders ahead of time for Vulkan.
package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hajimehoshi/ebiten/v2/internal/builtinshader"
	"github.com/hajimehoshi/ebiten/v2/internal/colormshader"
	"github.com/hajimehoshi/ebiten/v2/internal/legacyshader"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir/spirv"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type shaderInput struct {
	name   string
	source []byte
}

func run() error {
	source := flag.String("source-dir", "", "actual project Kage directory")
	engine := flag.String("engine-dir", "", "optional engine root: include builtin filter and vector/stencil shaders")
	out := flag.String("out", "", "new SPIR-V output directory")
	compiler := flag.String("compiler", "", "existing glslc executable")
	flag.Parse()
	if *source == "" || *out == "" || *compiler == "" {
		return fmt.Errorf("--source-dir, --out and --compiler required")
	}
	if _, err := os.Stat(*out); !os.IsNotExist(err) {
		return fmt.Errorf("SPIR-V output must be a new directory")
	}
	files, err := filepath.Glob(filepath.Join(*source, "*.kage"))
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("no source Kage shaders")
	}
	inputs := []shaderInput{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		inputs = append(inputs, shaderInput{filepath.Base(file), data})
	}
	if *engine != "" {
		inputs = append(inputs, shaderInput{"engine-clear.kage", []byte(builtinshader.ClearShaderSource)})
		for f := builtinshader.Filter(0); f < builtinshader.FilterCount; f++ {
			for a := builtinshader.Address(0); a < builtinshader.AddressCount; a++ {
				inputs = append(inputs, shaderInput{fmt.Sprintf("engine-filter-%d-%d.kage", f, a), builtinshader.ShaderSource(f, a)})
				inputs = append(inputs, shaderInput{fmt.Sprintf("engine-colorm-%d-%d.kage", f, a), colormshader.ShaderSource(colormshader.Filter(f), colormshader.Address(a))})
			}
		}
		for _, relative := range []string{"stencilbuffer.go", "vector/stencilshader.go"} {
			file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(*engine, relative), nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				value, ok := n.(*ast.ValueSpec)
				if !ok {
					return true
				}
				for index, expr := range value.Values {
					literal, ok := expr.(*ast.BasicLit)
					if !ok || literal.Kind != token.STRING {
						continue
					}
					text, err := strconv.Unquote(literal.Value)
					if err != nil || !strings.HasPrefix(text, "//kage:unit") {
						continue
					}
					prefix := strings.ReplaceAll(relative, "/", "-")
					inputs = append(inputs, shaderInput{strings.TrimSuffix(prefix, ".go") + "-" + value.Names[index].Name + ".kage", []byte(text)})
				}
				return true
			})
		}
	}
	if err = os.MkdirAll(*out, 0700); err != nil {
		return err
	}
	rows := []map[string]any{}
	seen := map[string]bool{}
	for _, input := range inputs {
		program, _, err := legacyshader.CompileShader(input.source)
		if err != nil {
			return fmt.Errorf("%s: %w", input.name, err)
		}
		id := shaderir.CalcSourceID(program.FragmentSource).String()
		if seen[id] {
			continue
		}
		seen[id] = true
		generated, err := spirv.Compile(program)
		if err != nil {
			return fmt.Errorf("%s: %w", input.name, err)
		}
		stem := strings.TrimSuffix(input.name, ".kage")
		row := map[string]any{"shader": input.name, "source_id": id, "kage_sha256": fmt.Sprintf("%x", sha256.Sum256(input.source)), "uniforms": generated.Uniforms, "uniform_buffer_bytes": generated.UniformBufferBytes, "sampler_count": generated.SamplerCount}
		for _, stage := range []struct{ suffix, source string }{{"vert", generated.Vertex}, {"frag", generated.Fragment}} {
			file := filepath.Join(*out, stem+"."+stage.suffix)
			if err = os.WriteFile(file, []byte(stage.source), 0600); err != nil {
				return err
			}
			command := exec.Command(*compiler, "--target-env=vulkan1.1", "-O0", "-fshader-stage="+stage.suffix, file, "-o", file+".spv")
			command.Stdout, command.Stderr = os.Stdout, os.Stderr
			if err = command.Run(); err != nil {
				return fmt.Errorf("%s %s: %w", input.name, stage.suffix, err)
			}
			data, err := os.ReadFile(file + ".spv")
			if err != nil {
				return err
			}
			if len(data) < 20 || len(data)%4 != 0 || binary.LittleEndian.Uint32(data) != 0x07230203 {
				return fmt.Errorf("invalid SPIR-V %s", file)
			}
			row[stage.suffix+"_spirv_bytes"] = len(data)
			row[stage.suffix+"_spirv_sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		rows = append(rows, row)
	}
	report := map[string]any{"scope": "Project and optional engine Kage compiled ahead of time for native Vulkan; compilation alone is not UI/pixel/resource acceptance.", "shader_count": len(rows), "stage_count": len(rows) * 2, "passed": true, "ahead_of_time_compiled": true, "pixel_acceptance": false, "project_vulkan_backend_integrated": false, "engine_shaders_included": *engine != "", "shaders": rows}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(*out, "kage-spirv.json"), append(data, '\n'), 0600); err != nil {
		return err
	}
	fmt.Printf("Native Vulkan SPIR-V compiled: %d shaders, %d stages\n", len(rows), len(rows)*2)
	return nil
}
