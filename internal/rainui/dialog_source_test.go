package rainui

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func TestDialogsMatchFullProductionDOM(t *testing.T) {
	b, e := os.ReadFile("testdata/overlay-source.json")
	if e != nil {
		t.Fatal(e)
	}
	type box struct{ X, Y, W, H float64 }
	var ref struct {
		FullDOM bool
		Frames  []struct {
			Width, Height float64
			Name          string
			Layout        map[string][]box
		}
	}
	if e = json.Unmarshal(b, &ref); e != nil {
		t.Fatal(e)
	}
	if !ref.FullDOM {
		t.Fatal("reference must include production HTML and all styles")
	}
	check := func(got rect, want box, context string) {
		t.Helper()
		for _, p := range [][2]float64{{got.x, want.X}, {got.y, want.Y}, {got.w, want.W}, {got.h, want.H}} {
			if math.Abs(p[0]-p[1]) > .04 {
				t.Fatalf("%s got %+v want %+v", context, got, want)
			}
		}
	}
	for _, frame := range ref.Frames {
		if frame.Name == "wallpaper" {
			want := frame.Layout["#wallpaper-popover"][0]
			// Approved extension: one additional 26px blur row; other source
			// dimensions and the original fixture remain unchanged.
			want.H += 26
			check(wallpaperGeometry(frame.Width), want, "wallpaper with blur row")
			continue
		}
		if frame.Name == "backups" || frame.Name == "diagnostics" || frame.Name == "diagnosticResults" {
			continue
		}
		wanted := frame.Layout["#glass-modal"][0]
		body := frame.Layout["#modal-body"][0]
		widths := []float64{}
		for _, a := range frame.Layout["#modal-actions .btn"] {
			widths = append(widths, a.W)
		}
		l := dialogGeometry(frame.Width, frame.Height, 540, body.H, widths, false)
		check(l.box, wanted, frame.Name)
		check(l.body, body, frame.Name+" body")
		for i, a := range frame.Layout["#modal-actions .btn"] {
			check(l.actions[i], a, frame.Name+" action")
		}
	}
}

func TestDiagnosticRowsMatchFullProductionDOM(t *testing.T) {
	b, e := os.ReadFile("testdata/overlay-source.json")
	if e != nil {
		t.Fatal(e)
	}
	type box struct{ X, Y, W, H float64 }
	var ref struct {
		Frames []struct {
			Name   string
			Layout struct {
				DiagnosticRows []map[string]box `json:"diagnosticRows"`
			}
		}
	}
	if e = json.Unmarshal(b, &ref); e != nil {
		t.Fatal(e)
	}
	fonts, e := loadFonts()
	if e != nil {
		t.Fatal(e)
	}
	defer fonts.close()
	g := &Game{fonts: fonts, scale: 1}
	rows := []diagnosticRow{
		{name: "Google / HTTPS", route: "当前分流路径", detail: "隔离布局样例：等待真实检测结果", label: "未检测", response: "—"},
		{name: "长服务名称用于确认诊断信息保留", route: "当前分流路径", detail: "隔离布局样例：较长的错误说明应完整换行，不能挤掉右侧结果。", label: "失败", response: "未发出网络请求"},
	}
	checked := 0
	for _, f := range ref.Frames {
		if f.Name != "diagnosticResults" {
			continue
		}
		for i, want := range f.Layout.DiagnosticRows {
			row := want["row"]
			got := g.diagnosticLayout(rows[i], rect{row.X, row.Y, row.W, 0})
			pairs := [][2]float64{{got.box.h, row.H}, {got.left.x, want["detail"].X}, {got.left.w, want["detail"].W}, {got.right.x, want["result"].X}, {got.right.w, want["result"].W}}
			for _, p := range pairs {
				if math.Abs(p[0]-p[1]) > .04 {
					t.Fatalf("diagnostic %d: got %v want %v", i, p[0], p[1])
				}
			}
			checked++
		}
	}
	if checked != 4 {
		t.Fatal("diagnostic full DOM samples missing", checked)
	}
}

func TestLongDialogKeepsFooterReachable(t *testing.T) {
	for _, size := range [][2]float64{{900, 600}, {1280, 800}, {460, 600}} {
		l := dialogGeometry(size[0], size[1], 540, 9000, []float64{88, 88.97, 52}, false)
		if l.box.y < 32 || l.box.y+l.box.h > size[1]-32+.001 {
			t.Fatal(l)
		}
		for _, b := range l.actions {
			if b.y < l.body.y+l.body.h+13 || b.y+b.h > l.box.y+l.box.h-19.99 {
				t.Fatal("footer overlaps scrollable body", l)
			}
		}
	}
}
func TestOverlaySpringIsIndependentOfFrameRate(t *testing.T) {
	for _, kind := range []string{"nodes", "diagnostics", "nodeSheet"} {
		a, b := overlayMotion{kind: kind}, overlayMotion{kind: kind}
		a.to(1)
		b.to(1)
		for range 24 {
			a.step(1.0 / 60)
		}
		for range 12 {
			b.step(1.0 / 30)
		}
		if math.Abs(a.value-b.value) > 1e-9 {
			t.Fatal("spring changed with frame cadence", kind, a, b)
		}
		a.to(0)
		for range 20 {
			a.step(1.0 / 60)
		}
		if a.value != 0 {
			t.Fatal("closed overlay still active", kind, a)
		}
	}
}
