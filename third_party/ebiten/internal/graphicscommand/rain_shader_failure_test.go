package graphicscommand

import (
	"errors"
	"image"
	"strings"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
	"github.com/hajimehoshi/ebiten/v2/internal/shaderir"
)

type failedShaderDriver struct {
	graphicsdriver.Graphics
	err error
}

func TestRainReflectionOnlyShaderRejectsSourceCompilerBackend(t *testing.T) {
	reflection := (&shaderir.Program{}).UniformReflection()
	shader := &Shader{id: 8}
	create := &newShaderCommand{result: shader, ir: reflection}
	driver := failedShaderDriver{err: errors.New("must not enter this source compiler")}
	err := create.Exec(nil, driver, 0)
	if err == nil || !strings.Contains(err.Error(), "explicitly precompiled backend") || shader.creationErr != err {
		t.Fatalf("unsafe reflection-only backend was not rejected: %v", err)
	}
}

func (d failedShaderDriver) NewShader(*shaderir.Program) (graphicsdriver.Shader, error) {
	return nil, d.err
}

func TestRainQueuedDrawPreservesFailedShaderCreation(t *testing.T) {
	expected := errors.New("missing native SPIR-V asset")
	shader := &Shader{id: 7}
	create := &newShaderCommand{result: shader}
	driver := failedShaderDriver{err: expected}
	if err := create.Exec(nil, driver, 0); !errors.Is(err, expected) {
		t.Fatalf("shader creation lost original error: %v", err)
	}
	draw := &drawTrianglesCommand{shader: shader, dstRegions: []graphicsdriver.DstRegion{{Region: image.Rect(0, 0, 1, 1), IndexCount: 6}}}
	// Other GPU owners are deliberately absent: failure must return before any
	// driver access, including during the engine's queued shutdown dispatch.
	if err := draw.Exec(nil, driver, 0); !errors.Is(err, expected) {
		t.Fatalf("queued draw lost original error: %v", err)
	}
	shader.creationErr = nil
	if err := draw.Exec(nil, driver, 0); err == nil {
		t.Fatal("uninitialized shader accepted")
	}
	draw.shader = nil
	if err := draw.Exec(nil, driver, 0); err == nil {
		t.Fatal("absent shader accepted")
	}
}
