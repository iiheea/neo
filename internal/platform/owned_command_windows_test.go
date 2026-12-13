package platform

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestOwnedShortCommand(t *testing.T) {
	if mode := os.Getenv("RAIN_TEST_OWNED_SHORT_CHILD"); mode != "" {
		_, _ = os.Stdout.Write(bytes.Repeat([]byte("x"), 96<<10))
		if mode == "cancel" {
			time.Sleep(10 * time.Second)
		}
		if mode == "fail" {
			os.Exit(3)
		}
		os.Exit(0)
	}
	for _, mode := range []string{"ok", "fail", "cancel"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestOwnedShortCommand$")
		HideCommand(cmd)
		cmd.Env = append(os.Environ(), "RAIN_TEST_OWNED_SHORT_CHILD="+mode)
		_, before, changed := MemoryParticipants()
		if mode == "cancel" {
			go func() {
				select {
				case <-changed:
					cancel()
				case <-ctx.Done():
				}
			}()
		}
		out, err := OwnedCombinedOutput(cmd)
		cancel()
		_, after, _ := MemoryParticipants()
		if after != before || (err == nil) != (mode == "ok") || mode != "cancel" && len(out) != 64<<10 {
			t.Fatalf("mode=%s participants=%d vs %d output=%d err=%v", mode, before, after, len(out), err)
		}
	}
}
