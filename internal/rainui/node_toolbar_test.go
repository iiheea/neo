package rainui

import "testing"

func TestNodeSourceTabsUseGlobalCardAppearance(t *testing.T) {
	for _, shade := range []float64{0, .4, .7123287671, 1} {
		style := nodeToolbarMaterial(true, shade, 0, .11)
		if len(style.tint) != 4 || style.tint[3] != float32(shade) {
			t.Fatalf("global shade %.3f was not applied to the source tab shell: %v", shade, style.tint)
		}
		if len(style.border) != 4 || style.border[3] != .11 {
			t.Fatalf("source tab border was not retained: %v", style.border)
		}
		hover := nodeToolbarMaterial(true, shade, 1, .16)
		if hover.tint[3] != float32(min(1, shade+.08)) || hover.border[3] != .16 || hover.blur != 22 {
			t.Fatalf("wallpaper hover style did not follow global theme: %+v", hover)
		}
	}
}

func TestNodeSourceTabsWrapLongNamesAndKeepEveryButtonInsidePage(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, fields: map[string]*editField{}, scale: 1}
	area := rect{x: 20, y: 40, w: 1000, h: 34}
	longName := "Seattle-订阅标题-very-long-Seattle-订阅标题-very-long-Seattle-订阅标题-very-long-Seattle-订阅标题-very-long-Seattle-订阅标题-very-long-Seattle-订阅标题-very-long"
	names := []string{"全部来源", longName, "东京备用订阅", "手动添加"}
	viewport, buttons, lines := g.prepareNodeSourceTabs(area, names)
	if viewport.w > area.w*.65+.01 || viewport.x < area.x || viewport.x+viewport.w > area.x+area.w+.01 {
		t.Fatalf("source tabs escaped the original 65%% header region: area=%+v tabs=%+v", area, viewport)
	}
	if len(buttons) != len(names) || len(lines) != len(names) {
		t.Fatalf("source tab layout lost entries: buttons=%d lines=%d names=%d", len(buttons), len(lines), len(names))
	}
	if len(lines[1]) < 2 || buttons[1].h <= 26 {
		t.Fatalf("long subscription title was not wrapped into a taller tab: lines=%v box=%+v", lines[1], buttons[1])
	}
	for i, button := range buttons {
		if button.x < viewport.x || button.y < viewport.y || button.x+button.w > viewport.x+viewport.w+.01 || button.y+button.h > viewport.y+viewport.h+.01 {
			t.Fatalf("source tab %d is clipped by its shell: button=%+v shell=%+v", i, button, viewport)
		}
		for j, line := range lines[i] {
			if measured := g.weightedWidth(line, 11.5, 600, false); measured > button.w-22+.5 {
				t.Fatalf("source tab %d line %d exceeds its available width: %.2f > %.2f (%q)", i, j, measured, button.w-22, line)
			}
		}
		for j := 0; j < i; j++ {
			if button.intersects(buttons[j]) {
				t.Fatalf("source tabs %d and %d overlap: %+v %+v", i, j, buttons[j], button)
			}
		}
	}
}

func TestNodeSourceTabsKeepShortNamesOnSingleRow(t *testing.T) {
	f, err := loadFonts()
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	g := &Game{fonts: f, fields: map[string]*editField{}, scale: 1}
	area := rect{x: 20, y: 40, w: 1000, h: 34}
	viewport, buttons, lines := g.prepareNodeSourceTabs(area, []string{"全部来源", "Rain Tokyo", "Rain Seattle", "手动添加"})
	if viewport.x != area.x+area.w-viewport.w || viewport.h != 34 {
		t.Fatalf("short source tabs should retain the compact, right-aligned header: %+v", viewport)
	}
	for i := range buttons {
		if len(lines[i]) != 1 || buttons[i].h != 26 {
			t.Fatalf("short source name unexpectedly wrapped: lines=%v button=%+v", lines[i], buttons[i])
		}
	}
}
