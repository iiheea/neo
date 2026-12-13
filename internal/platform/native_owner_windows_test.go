//go:build windows

package platform

import (
	"errors"
	"testing"
)

func TestNativeOwnerJoinsInitializationFailure(t *testing.T) {
	var owner nativeOwner
	done, ready := make(chan struct{}), make(chan error, 1)
	want := errors.New("rejected initialization")
	owner.start(done, ready, func() { ready <- want })
	if err := <-ready; err != want {
		t.Fatal("initialization error was lost")
	}
	owner.join(done)
	owner.join(done)
	assertNativeOwnerReleased(t, &owner)
}

func assertNativeOwnerReleased(t *testing.T, owner *nativeOwner) {
	t.Helper()
	if owner.id == 0 || owner.id == nativeStartupThread {
		t.Fatalf("native window used nonjoinable startup thread: %d", owner.id)
	}
	if owner.err != nil || !owner.joined.Load() || owner.handle.Load() != 0 {
		t.Fatalf("native owner not fully released: joined=%t handle=%d err=%v", owner.joined.Load(), owner.handle.Load(), owner.err)
	}
	if owner.stop != 0 {
		t.Fatal("native owner retained its close event")
	}
}
