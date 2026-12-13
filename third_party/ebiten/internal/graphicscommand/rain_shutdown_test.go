package graphicscommand

import (
	"errors"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
)

type shutdownFixture struct {
	graphicsdriver.Graphics
	calls int
	err   error
}

func (f *shutdownFixture) Shutdown() error { f.calls++; return f.err }

func TestRainNativeDriverShutdownPropagatesFailure(t *testing.T) {
	expected := errors.New("device shutdown failure")
	fixture := &shutdownFixture{err: expected}
	if err := ShutdownDriver(fixture); !errors.Is(err, expected) || fixture.calls != 1 {
		t.Fatalf("shutdown lost its driver error or ownership: err=%v calls=%d", err, fixture.calls)
	}
	// Existing drivers without the optional lifecycle remain unaffected.
	if err := ShutdownDriver(nil); err != nil {
		t.Fatal(err)
	}
}
