package rainui

import (
	"math"
	"testing"
)

func TestOperationErrorExpiresWithoutCuttingVisibleText(t *testing.T) {
	s := operationState{phase: "error", message: "失败", until: 6}
	for i := 1; i <= 60; i++ {
		s.stepResult(float64(i)/60, 1.0/60, false)
	}
	if s.result != 1 || s.opacity != 1 {
		t.Fatal("error did not fully appear")
	}
	// The text fades first, while the complete layout height remains allocated.
	s.stepResult(6.1, .1, false)
	if s.result != 1 || s.opacity >= 1 || s.opacity <= 0 {
		t.Fatal("error collapsed before fading its text")
	}
	beforeH, beforeA := s.result, s.opacity
	s.stepResult(6.11, .001, true)
	if math.Abs(beforeH-s.result) > .01 || math.Abs(beforeA-s.opacity) > .01 {
		t.Fatal("hover reversal jumped")
	}
	for i := 0; i < 60; i++ {
		s.stepResult(7, 1.0/60, true)
	}
	if s.result != 1 || s.opacity != 1 {
		t.Fatal("hover did not preserve expired error")
	}
	for i := 0; i < 60; i++ {
		s.stepResult(8, 1.0/60, false)
	}
	if s.result != 0 || s.opacity != 0 || s.stepResult(9, .1, false) {
		t.Fatal("hidden error keeps drawing")
	}
}

func TestOperationProgressAndResultStates(t *testing.T) {
	g := Game{}
	s := g.operation("app-update")
	s.phase = "downloading"
	for _, c := range []struct{ message, label string }{
		{"下载 51.7 %", "52% · 暂停"}, {"下载 999%", "100% · 暂停"},
		{"校验 100%", "安装中"}, {"等待下载", "暂停下载"},
	} {
		g.operationProgress("app-update", c.message)
		if got := s.label("检查更新"); got != c.label {
			t.Fatalf("%q: %q", c.message, got)
		}
	}
	for _, phase := range []string{"latest", "available", "done"} {
		g.finishOperation("app-update", phase, "结果样例")
		s.stepResult(g.clock+.1, .1, false)
		if s.opacity <= 0 || s.opacity >= 1 || s.result != 1 {
			t.Fatalf("%s: missing success fade", phase)
		}
		s.stepResult(g.clock+7, .1, false)
		if s.opacity != 1 || s.result != 1 {
			t.Fatalf("%s incorrectly expired", phase)
		}
		_, dot := operationResultColors(phase)
		if dot.G != 217 {
			t.Fatal("success result uses error dot")
		}
	}
}

func TestOperationWithoutControllerNeverStartsMaintenance(t *testing.T) {
	g := Game{}
	g.beginOperation("app-update")
	s := g.operation("app-update")
	if s.busy() || s.phase != "error" || s.previewDeadline != 0 {
		t.Fatal("missing controller started maintenance")
	}
	if g.maintenance != nil {
		t.Fatal("missing controller allocated a network worker")
	}
	// Only the explicitly isolated preview owns a delayed demonstration result.
	g = Game{options: Options{Preview: true}}
	g.beginOperation("app-update")
	if !g.operation("app-update").busy() || g.operation("app-update").previewDeadline == 0 {
		t.Fatal("preview feedback not isolated")
	}
}

func TestCachedBusyFeedbackKeepsDrawingOnlyItsVisibleCategory(t *testing.T) {
	g := Game{page: 4, baseBuilds: 3, frames: 100}
	s := g.operation("app-update")
	s.phase, s.seenBuild = "checking", 3
	g.stepOperations(1.0 / 60)
	if g.dirty {
		t.Fatal("busy particles invalidated the cached settings page")
	}
	g.dirty = false
	g.baseBuilds++ // A different settings category has replaced that cache.
	g.stepOperations(1.0 / 60)
	if g.dirty {
		t.Fatal("invisible busy control redraws another category")
	}
}
