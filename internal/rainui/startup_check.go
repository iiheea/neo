package rainui

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"rain/internal/client"
	"rain/internal/model"
	"rain/internal/platform"
	"rain/internal/store"
)

type startupEvidence struct {
	At            time.Time `json:"at"`
	DataDir       string    `json:"data_dir"`
	Nodes         int       `json:"nodes"`
	Subscriptions int       `json:"subscriptions"`
	Wallpaper     bool      `json:"wallpaper_loaded"`
	Dim           float64   `json:"dim"`
	Shade         float64   `json:"shade"`
	CardBlur      float64   `json:"card_blur"`
	SavedAccount  bool      `json:"saved_account_present"`
	AccountSHA256 string    `json:"loaded_account_sha256,omitempty"`
	PID           int       `json:"pid"`
	Executable    string    `json:"executable"`
}

func currentStartupEvidence(g *Game) startupEvidence {
	present, fingerprint := g.controller.LoadedFingerprint()
	executable, _ := os.Executable()
	return startupEvidence{At: time.Now(), DataDir: g.dir, Nodes: len(g.view.State.Nodes), Subscriptions: len(g.view.State.Subscriptions), Wallpaper: g.wallpaper != nil, Dim: g.appearance.Dim, Shade: g.appearance.Shade, CardBlur: g.appearance.CardBlur, SavedAccount: present, AccountSHA256: fingerprint, PID: os.Getpid(), Executable: executable}
}

// One bounded record per normal launch. It contains no node identities,
// addresses or subscription URLs and never adds work to the frame loop.
func writeStartupEvidence(g *Game) error {
	if err := os.MkdirAll(g.dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(currentStartupEvidence(g), "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(g.dir, ".startup-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err := store.ReplaceFile(f.Name(), filepath.Join(g.dir, "startup.json")); err != nil {
		return err
	}
	history := filepath.Join(g.dir, "startup-history")
	if err := os.MkdirAll(history, 0700); err != nil {
		return err
	}
	name := "startup-" + time.Now().Format("20060102-150405.000000000") + ".json"
	if err := os.WriteFile(filepath.Join(history, name), b, 0600); err != nil {
		return err
	}
	entries, err := filepath.Glob(filepath.Join(history, "startup-*.json"))
	if err != nil {
		return err
	}
	sort.Strings(entries)
	for len(entries) > 5 {
		if err := os.Remove(entries[0]); err != nil {
			return err
		}
		entries = entries[1:]
	}
	return nil
}

type startupCheck struct {
	want   model.State
	pages  []int
	err    error
	opaque bool
	usage  []platform.Usage
}

func startupPageCaptureName(page int) (string, bool) {
	names := [...]string{"normal-startup.png", "nodes.png", "subscriptions.png", "logs.png", "settings.png"}
	if page < 0 || page >= len(names) {
		return "", false
	}
	return names[page], true
}

func newStartupCheck(g *Game) (*startupCheck, error) {
	s, err := store.Load(g.dir)
	if err != nil {
		return nil, err
	}
	if len(s.Nodes) == 0 || len(s.Subscriptions) == 0 {
		return nil, fmt.Errorf("普通启动检查需要已保存的节点和订阅")
	}
	if err := validateStartupView(s, g.view); err != nil {
		return nil, err
	}
	return &startupCheck{want: s}, nil
}

func validateStartupView(want model.State, got client.View) error {
	if !reflect.DeepEqual(want.Nodes, got.State.Nodes) || !reflect.DeepEqual(want.Subscriptions, got.State.Subscriptions) || want.SelectedID != got.State.SelectedID || want.PrimarySubscriptionID != got.State.PrimarySubscriptionID {
		return fmt.Errorf("普通启动的界面数据与保存数据不一致；停止检查，原文件未修改")
	}
	return nil
}

func (s *startupCheck) capture(g *Game, screen *ebiten.Image) {
	if s.err != nil || g.pageElapsed < .4 {
		return
	}
	for _, page := range s.pages {
		if page == g.page {
			return
		}
	}
	if s.err = validateStartupView(s.want, g.view); s.err != nil {
		g.quit = true
		return
	}
	if _, s.err = platform.AutomatedWindowStateNow(); s.err != nil {
		g.quit = true
		return
	}
	var img *image.RGBA
	if g.page == 0 || g.options.CaptureDir != "" {
		img = image.NewRGBA(screen.Bounds())
		screen.ReadPixels(img.Pix)
	}
	if g.page == 0 {
		s.opaque = true
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] != 255 {
				s.opaque = false
				break
			}
		}
		if !s.opaque {
			s.err = fmt.Errorf("普通启动画面存在非预期的桌面透空")
			g.quit = true
			return
		}
		if g.wallpaper == nil {
			tools := g.layoutChrome(g.content.x, pageNames[0]).tools
			c := img.RGBAAt(int((tools.x+tools.w/2)*g.scale), int((tools.y+tools.h-4)*g.scale))
			if c.R > 180 || c.G > 180 || c.B > 180 {
				s.err = fmt.Errorf("无壁纸时标题工具栏出现白底")
				g.quit = true
				return
			}
		}
	}
	if g.options.CaptureDir != "" {
		name, ok := startupPageCaptureName(g.page)
		if !ok {
			s.err = fmt.Errorf("未知的页面编号 %d，无法保存检查画面", g.page)
			g.quit = true
			return
		}
		if s.err = os.MkdirAll(g.options.CaptureDir, 0700); s.err != nil {
			g.quit = true
			return
		}
		f, err := os.Create(filepath.Join(g.options.CaptureDir, name))
		if err == nil {
			s.err = png.Encode(f, img)
			closeErr := f.Close()
			if s.err == nil {
				s.err = closeErr
			}
		} else {
			s.err = err
		}
		if s.err != nil {
			g.quit = true
			return
		}
	}
	s.pages = append(s.pages, g.page)
	s.usage = append(s.usage, platform.UsageNow())
}

func (s *startupCheck) finish(g *Game, runErr error) error {
	if runErr != nil {
		return runErr
	}
	if s.err != nil {
		return s.err
	}
	if len(s.pages) != len(pageNames) || !s.opaque {
		return fmt.Errorf("普通启动检查未覆盖全部页面")
	}
	if err := validateStartupView(s.want, g.view); err != nil {
		return err
	}
	if g.options.CaptureDir == "" {
		return nil
	}
	report := map[string]any{"passed": true, "normal_controller": true, "startup": currentStartupEvidence(g), "checked_pages": s.pages, "canvas_opaque": s.opaque, "usage_samples": s.usage, "frames": g.frames, "network_actions": false}
	b, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(g.options.CaptureDir, "startup-check.json"), b, 0600)
}
