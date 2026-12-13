package client

import (
	"context"
	"errors"
	"testing"
	"time"

	"rain/internal/kernel"
	"rain/internal/probe"
)

func TestExitVerificationIsOncePerSessionAndCancelsOnDisconnect(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	started, stopped := make(chan struct{}, 2), make(chan struct{}, 2)
	c.exitProbe = func(ctx context.Context, _ int) (probe.Exit, error) {
		started <- struct{}{}
		<-ctx.Done()
		stopped <- struct{}{}
		return probe.Exit{}, ctx.Err()
	}
	c.status = kernel.Status{Phase: kernel.Running, NodeID: "one", Since: time.Now()}
	c.syncExit(kernel.Status{})
	awaitExitSignal(t, started)
	for range 50 {
		c.syncExit(c.status)
	}
	select {
	case <-started:
		t.Fatal("unchanged session triggered repeated verification")
	default:
	}
	previous := c.status
	c.status = kernel.Status{}
	c.syncExit(previous)
	awaitExitSignal(t, stopped)
	if c.exit.Checking || c.exit.IP != "" || c.exitCancel != nil {
		t.Fatal("stopped session kept exit state")
	}
	// Reconnecting the same node is a fresh observation, even with the same IP.
	c.status = kernel.Status{Phase: kernel.Running, NodeID: "one", Since: time.Now().Add(time.Second)}
	c.syncExit(previous)
	awaitExitSignal(t, started)
	c.status = kernel.Status{}
	c.syncExit(previous)
	awaitExitSignal(t, stopped)
}

func TestExitQueuedResultCannotOverwriteNewSession(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{IP: "8.8.8.8", Country: "US"}, nil }
	c.status = kernel.Status{Phase: kernel.Running, NodeID: "old", Since: time.Now()}
	c.startExitCheck()
	var oldResult func()
	select {
	case oldResult = <-c.posted:
	case <-time.After(time.Second):
		t.Fatal("verification did not finish")
	}
	previous := c.status
	c.status = kernel.Status{}
	c.syncExit(previous)
	c.status = kernel.Status{Phase: kernel.Running, NodeID: "new", Since: time.Now().Add(time.Second)}
	oldResult()
	if c.exit.IP != "" {
		t.Fatal("queued exit from an older session was accepted")
	}
}

func awaitExitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(time.Second):
		t.Fatal("verification lifecycle did not finish")
	}
}

func TestExitRefreshPreservesOnlyCurrentSessionResult(t *testing.T) {
	c := New(t.TempDir(), true)
	defer c.Close()
	c.check = false
	c.status = kernel.Status{Phase: kernel.Running, NodeID: "current", Since: time.Now()}
	c.exit = ExitView{Exit: probe.Exit{IP: "203.0.113.8", Country: "JP"}}
	c.exitProbe = func(context.Context, int) (probe.Exit, error) { return probe.Exit{}, errors.New("test failure") }
	c.startExitCheck()
	if !c.exit.Checking || c.exit.IP != "203.0.113.8" || !c.exit.Previous {
		t.Fatal("refresh discarded measured IP")
	}
	select {
	case finish := <-c.posted:
		finish()
	case <-time.After(time.Second):
		t.Fatal("refresh did not finish")
	}
	if c.exit.Checking || !c.exit.Failed || !c.exit.Previous || c.exit.IP != "203.0.113.8" {
		t.Fatal("failure lost or mislabelled previous sample")
	}
	before := c.status
	c.status = kernel.Status{}
	c.syncExit(before)
	if c.exit.IP != "" || c.exit.Previous {
		t.Fatal("previous session leaked after disconnect")
	}
	// A direct running-to-running session replacement must also clear it,
	// even if no intermediate idle status was observed by the UI.
	c.status = before
	c.exit = ExitView{Exit: probe.Exit{IP: "203.0.113.8"}}
	c.status.Since = before.Since.Add(time.Second)
	c.syncExit(before)
	if c.exit.IP != "" || c.exit.Previous || !c.exit.Checking {
		t.Fatal("direct session replacement kept previous result")
	}
}
