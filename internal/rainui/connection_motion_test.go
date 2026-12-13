package rainui

import (
	"rain/internal/client"
	"rain/internal/kernel"
	"strings"
	"testing"
)

func isolatedConnectionGame(t *testing.T) *Game {
	t.Helper()
	c := client.New(t.TempDir(), true)
	t.Cleanup(c.Close)
	if err := c.PreviewState(isolatedVisualState(false)); err != nil {
		t.Fatal(err)
	}
	c.Poll()
	return &Game{options: Options{Preview: true}, controller: c, view: c.View(), orb: newOrb()}
}

func TestInteractivePreviewNeverContainsStressCopy(t *testing.T) {
	for _, node := range isolatedVisualState(false).Nodes {
		if strings.Contains(node.Name, "用于验证") || strings.Contains(node.Name, "very-long") {
			t.Fatal("automated layout copy leaked into the interactive preview")
		}
	}
	if !strings.Contains(isolatedVisualState(true).Nodes[0].Name, "very-long") {
		t.Fatal("long-name coverage was removed instead of isolated")
	}
}

func TestConnectionActivationDrivesPendingPressAndCancellation(t *testing.T) {
	g := isolatedConnectionGame(t)
	g.orb.clock = 12
	g.activateConnection()
	if g.orb.state != "thinking" || g.orb.pressed != 12 || !g.connectionWavesRunning() {
		t.Fatal("activation did not immediately run the source press/thinking/wave feedback")
	}
	deadline := g.connection.previewDeadline
	g.clock = .1
	g.activateConnection()
	if g.connection.previewDeadline != deadline || g.connection.phase != "connecting" {
		t.Fatal("source 230ms debounce did not reject a duplicate activation")
	}
	g.clock = .3
	g.activateConnection()
	if g.connection.phase != "cancelling" || g.orb.state != "idle" || g.connectionWavesRunning() {
		t.Fatal("second activation did not cancel from the current animation")
	}
	g.clock = .6
	g.stepConnectionMotion()
	if g.connection.phase != "idle" || g.connection.previewDeadline != 0 {
		t.Fatal("cancel did not settle")
	}
	if g.view.Status.Phase != kernel.Idle || g.view.Exit.IP != "" {
		t.Fatal("visual preview invented a real connection or exit")
	}
}

func TestConnectionPreviewFailureRecoversAndDoesNotConnect(t *testing.T) {
	g := isolatedConnectionGame(t)
	g.activateConnection()
	g.clock = 1.3
	g.stepConnectionMotion()
	if g.orb.state != "error" || g.connection.phase != "failed" {
		t.Fatal("preview's unavailable backend did not produce the source failure feedback")
	}
	g.clock = 3
	g.stepConnectionMotion()
	if g.orb.state != "idle" || g.connection.phase != "idle" {
		t.Fatal("failure feedback did not return to idle")
	}
	g.controller.Poll()
	if g.controller.View().Status.Phase != kernel.Idle || g.controller.View().Exit.IP != "" {
		t.Fatal("preview started networking or invented an exit")
	}
}

func TestExitRefreshDoesNotReplayConnectionAnimation(t *testing.T) {
	g := &Game{orb: newOrb()}
	g.view.Status.Phase = kernel.Running
	g.view.Exit.Checking = true
	g.stepConnectionMotion()
	if g.orb.state != "done" {
		t.Fatal("connection outcome waited for unrelated exit lookup")
	}
	g.clock = 1.1
	g.stepConnectionMotion()
	if g.orb.state != "idle" || g.connection.phase != "connected" {
		t.Fatal("success did not settle after the source 1000ms")
	}
	g.view.Exit.Checking = false
	g.view.Exit.Failed = true
	g.stepConnectionMotion()
	g.view.Exit.Failed = false
	g.view.Exit.IP = "192.0.2.1"
	g.stepConnectionMotion()
	if g.orb.state != "idle" || g.connection.phase != "connected" {
		t.Fatal("an exit refresh replayed the connect/check animation")
	}
}

func TestConnectionStoppingPresentsCancelOrDisconnect(t *testing.T) {
	for _, pending := range []bool{false, true} {
		g := &Game{orb: newOrb()}
		if pending {
			g.view.Status.Phase = kernel.Starting
		} else {
			g.view.Status.Phase = kernel.Running
		}
		g.stepConnectionMotion()
		g.view.Status.Phase = kernel.Stopping
		g.stepConnectionMotion()
		want := "disconnecting"
		if pending {
			want = "cancelling"
		}
		if g.connection.phase != want || g.orb.state != "idle" {
			t.Fatalf("stopping: %s/%s", g.connection.phase, g.orb.state)
		}
		g.view.Status.Phase = kernel.Idle
		g.stepConnectionMotion()
		if g.connection.phase != "idle" {
			t.Fatal("stop did not settle")
		}
	}
}

func TestConnectionDoesNotPretendASynchronousValidationConnected(t *testing.T) {
	c := client.New(t.TempDir(), false)
	defer c.Close()
	c.Poll()
	g := &Game{controller: c, view: c.View(), orb: newOrb()}
	g.activateConnection()
	if g.orb.state != "idle" || g.connection.phase == "success" || g.view.Status.Phase != kernel.Idle {
		t.Fatal("missing selection played a connection success animation")
	}
}
