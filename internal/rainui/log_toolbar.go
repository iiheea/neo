package rainui

// The bounded kernel log reuses its layout until new records arrive.
import (
	"fmt"
	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/kernel"
	"strings"
)

func (g *Game) currentLogQuery() string {
	return strings.ToLower(strings.TrimSpace(g.fieldText("logSearch")))
}
func (g *Game) drawLogToolbar(dst *ebiten.Image, r rect) float64 {
	g.editor(dst, "logSearch", "筛选日志…", rect{r.x, r.y, max(160, r.w-160), 34}, false, 2048)
	label := "暂停"
	if g.logsPaused {
		label = "继续跟随"
	}
	g.nodeToolbarButton(dst, "logPause", label, rect{r.x + r.w - 140, r.y + 3.5, 74, 27}, func() { g.logsPaused = !g.logsPaused; g.dirty = true }, false)
	g.nodeToolbarButton(dst, "logExport", "导出", rect{r.x + r.w - 56, r.y + 3.5, 56, 27}, g.exportLogs, false)
	return 46
}
func (g *Game) exportLogs() {
	var out strings.Builder
	query := g.currentLogQuery()
	for _, l := range g.view.Logs {
		message := l.DisplayText()
		if query == "" || strings.Contains(strings.ToLower(message), query) {
			fmt.Fprintf(&out, "%s\t%s\n", l.At.Format("2006-01-02 15:04:05"), kernel.RedactLogForExport(message))
		}
	}
	g.saveExport("Rain-logs.txt", "文本 (*.txt)\x00*.txt\x00\x00", []byte(out.String()))
}
