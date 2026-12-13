package rainui

// Isolated visual state checks. Source constants are recorded in source_motion.go.
func (v *visualCheck) motionSteps(g *Game) {
	g.setPage(2)
	v.steps = []checkStep{
		{.5, "04-subscriptions-collapsed-a", nil},
		{.85, "05-subscriptions-collapsed-b", nil},
		{1, "motion-page-entry", func(g *Game) { g.setPage(4) }},
		{1.5, "motion-settings-category", func(g *Game) { g.settingsCategory = 2; g.dirty = true }},
		{2, "motion-switch", func(g *Game) {
			g.settingsCategory = 0
			row := sourceSettings()[0].Items[0]
			if g.uiSwitches == nil {
				g.uiSwitches = map[string]bool{}
			}
			g.uiSwitches[row.Title] = true
			g.switches["settingsSwitch0-0"] = &switchMotion{from: 0, target: 1}
			g.dirty = true
		}},
		{2.5, "motion-feedback", func(g *Game) { g.settingsCategory = 4; g.beginOperation("app-update"); g.dirty = true }},
		{3, "motion-feedback-working", nil},
		{4, "motion-feedback-error", nil},
		{4.5, "motion-feedback-success", func(g *Game) { g.finishOperation("app-update", "latest", "隔离样例：已是最新版本") }},
		{5, "motion-feedback-available", func(g *Game) { g.finishOperation("app-update", "available", "隔离样例：发现可用更新") }},
		{5.5, "motion-feedback-progress", func(g *Game) {
			s := g.operation("app-update")
			s.phase = "downloading"
			g.operationProgress("app-update", "隔离样例：下载 51.7 %")
		}},
		{6, "motion-feedback-installing", func(g *Game) { g.operationProgress("app-update", "隔离样例：校验 100%") }},
		{6.5, "motion-feedback-done", func(g *Game) { g.finishOperation("app-update", "done", "隔离样例：操作完成") }},
		{7, "motion-page-reverse", func(g *Game) { g.setPage(0); g.setPage(2) }},
		{7.5, "", func(g *Game) { g.toggleSubscription("preview-a") }},
		{8.2, "06-subscriptions-expanded-a", nil},
		{8.6, "07-subscriptions-expanded-b", nil},
		{9, "", func(g *Game) { v.finish(g) }},
	}
	v.stepReady = g.clock + v.steps[0].at
}
func (v *visualCheck) checkMotionCapture(g *Game, name string) {
	if name == "motion-page-entry" || name == "motion-page-reverse" {
		if g.pageElapsed <= 0 || g.pageElapsed >= .28 || g.transitionImage == nil {
			v.failures = append(v.failures, name+": missing entry intermediate frame")
		}
	}
	if name == "motion-settings-category" && (g.settingsPosition == 0 || g.settingsPosition == 2) {
		v.failures = append(v.failures, name+": no slider intermediate position")
	}
	if name == "motion-switch" {
		s := g.switches["settingsSwitch0-0"]
		if s == nil || s.value <= 0 || s.value >= 1 {
			v.failures = append(v.failures, name+": missing switch intermediate frame")
		}
	}
	if name == "motion-feedback-working" && !g.operation("app-update").busy() {
		v.failures = append(v.failures, name+": missing busy feedback")
	}
	if name == "motion-feedback-error" && g.operation("app-update").phase != "error" {
		v.failures = append(v.failures, name+": missing error feedback")
	}
	if name == "motion-feedback-progress" {
		s := g.operation("app-update")
		if s.phase != "downloading" || !s.hasPercent || s.percent != 52 || s.label("") != "52% · 暂停" {
			v.failures = append(v.failures, name+": expected rounded download progress and pause action")
		}
	}
	if name == "motion-feedback-installing" && g.operation("app-update").label("") != "安装中" {
		v.failures = append(v.failures, name+": install label differs from source")
	}
}
