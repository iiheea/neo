// Package rainui renders Rain's glass interface and effects directly in Go/GPU.
package rainui

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hajimehoshi/ebiten/v2"
	"github.com/hajimehoshi/ebiten/v2/inpututil"
	"github.com/hajimehoshi/ebiten/v2/text/v2"
	"rain/internal/client"
	"rain/internal/kernel"
	"rain/internal/model"
	"rain/internal/platform"
)

//go:embed shaders/*.kage assets/*
var resources embed.FS

type hit struct {
	id     string
	r      rect
	action func()
	kind   string
}
type controlMotion struct{ hover, press float64 }
type subScene struct {
	amountLayer       *ebiten.Image
	amountRasterScale float64
	amountPhase       textLayerPhase
	summary           subscriptionSummary
	summaryKey        subscriptionSummaryKey
	summaryValid      bool
	fieldLayers       []*ebiten.Image
	fieldPhases       []textLayerPhase
	actionsLayer      *ebiten.Image
	actionsPhase      textLayerPhase
	actionHits        []hit

	disclosure
	feedback            disclosure
	feedbackResult      client.SubscriptionResult
	feedbackLines       []string
	feedbackText        string
	feedbackWidth       float64
	feedbackScale       float64
	rainParameters      map[string]any
	rainTime            float64
	r                   rect
	name, address       string
	layoutWidth         float64
	titleLines          []string
	fields              []subscriptionField
	updated             time.Time
	quota               model.SubscriptionQuota
	layoutRevision      uint64
	bend                metalBend
	ringGlow, badgeGlow metalGlow
	updateBounds        rect
	information         *ebiten.Image
	informationKey      subscriptionInfoKey
	informationHits     []hit
}
type Options struct {
	StartInTray         bool
	StabilityCheck      bool
	StabilitySeconds    int
	StartupCheck        bool
	Check               bool
	SubscriptionCheck   bool
	ShellCheck          bool
	TelemetryCheck      bool
	ControlsCheck       bool
	GlassControlsCheck  bool
	ThemeCheck          bool
	MotionCheck         bool
	OverlayCheck        bool
	UsageCheck          bool
	DisclosureCheck     bool
	HeroCheck           bool
	MemoryCheck         bool
	ResourceCheck       bool
	ConnectionCheck     bool
	GeometryCheck       bool
	ConnectivityCheck   bool
	TimingOnly          bool
	CheckScale          float64 // Offscreen layout verification only; never overrides an ordinary window.
	Preview             bool
	Measure             bool
	MeasurePresentation bool
	PresentationCheck   bool
	MeasureScene        string
	CaptureDir          string
	AppearanceDir       string
}
type Game struct {
	visualPreferences        platform.VisualPreferences
	visualCheckedAt          time.Time
	diagnostic               *diagnosticUI
	tray                     *platform.Tray
	maintenance              *maintenanceUI
	emptyGlyphs              emptyGlyphMemo
	modalLenses              []modalLens
	overview                 overviewCache
	trafficFill, trafficLine *ebiten.Image
	cacheClock               uint64
	cacheFrameStart          uint64
	cacheBudgetDirty         bool
	cacheBudgetRetry         int
	cacheEvictionScratch     []imageCacheEntry
	maskUsed                 map[maskKey]uint64
	modalForeground          *ebiten.Image
	modalForegroundHits      []hit
	modalForegroundBuilds    int
	inspectorContentBuilds   int
	subscriptionPartBuilds   [3]int
	paintingModal            bool
	modalSurface             rect
	inspectorCacheKey        inspectorContentKey
	inspectorCached          bool
	inspectorHits            []hit

	testSuspended bool

	choice                                                              *choiceMenu
	choiceLayer                                                         *ebiten.Image
	switchShader                                                        *ebiten.Shader
	switchBackdrop                                                      *ebiten.Image
	pagePaintTarget                                                     *ebiten.Image
	operations                                                          map[string]*operationState
	uiSwitches                                                          map[string]bool
	uiChoices                                                           map[string]string
	backupSelection                                                     []string
	backupDraft                                                         []string
	backupSource                                                        string
	modalDraft                                                          map[string]string
	modalUIError                                                        string
	lastDetailedUIError                                                 string
	logsPaused                                                          bool
	dir                                                                 string
	options                                                             Options
	entryChromeDirty                                                    bool
	entryHits                                                           []hit
	pageContentBuilds                                                   int
	controller                                                          *client.Controller
	startup                                                             *startupCheck
	view                                                                client.View
	fonts                                                               *fonts
	appearance                                                          appearance
	wallpaper, backdrop, base, material, mark, umbrella                 *ebiten.Image
	subscriptionPressLayer                                              *ebiten.Image
	panelShader, subscriptionRainShader, metalShader, maskShader        *ebiten.Shader
	sourceGlassShader                                                   *ebiten.Shader
	sourceCardPaintShader                                               *ebiten.Shader
	metalEffectShader, reflectionShader                                 *ebiten.Shader
	metalBuffers                                                        *metalBuffers
	metalBufferCache                                                    map[[2]int]*metalBuffers
	metalSprites                                                        map[metalSpriteKey]metalSprite
	metalPixels                                                         [96 * 96 * 4]byte
	metalSampleReadbacks                                                uint64
	metalSampleAt                                                       float64
	metalSampled                                                        bool
	metalSampleColors                                                   [128]metalSampleColor
	masks                                                               map[maskKey]*ebiten.Image
	textShadows                                                         map[textShadowKey]*textShadowImage
	textShadowBytes, textShadowBuilds                                   int
	textShadowMode                                                      textShadowMode
	sourceGlyphs                                                        map[sourceGlyphKey]*sourceGlyphImage
	textGlyphScratch                                                    []text.LazyGlyph
	textDrawScratch                                                     []sourceTextDraw
	icons                                                               map[string]*ebiten.Image
	shadowAssets                                                        map[string]*shadowAsset
	heroContent                                                         *ebiten.Image
	heroBounds                                                          rect
	heroNative                                                          *nativeHeroWaves
	heroNativeErr                                                       error
	heroWaveClock                                                       float64
	heroWaveBaked                                                       bool
	heroWaveBuilds                                                      int
	w, h, scale                                                         float64
	dirty, backgroundDirty, quit, minimized                             bool
	page                                                                int
	pageElapsed                                                         float64
	navAt, navTarget, navVelocity, navElapsed                           float64
	rail                                                                disclosure
	hits, baseHits                                                      []hit
	hovered, pressed                                                    string
	mouseX, mouseY                                                      float64
	pointerActive, pointerDirty                                         bool
	drag                                                                bool
	dragX, dragY, windowX, windowY                                      int
	scenes                                                              map[string]*subScene
	orb                                                                 *orb
	connection                                                          connectionMotion
	orbRect                                                             rect
	lastPhase                                                           kernel.Phase
	effectUntil                                                         float64
	clock                                                               float64
	motionStillTime                                                     float64
	scroll                                                              [5]float64
	content                                                             rect
	totalHeight                                                         float64
	logCaches                                                           [2]logListCache
	trafficPlots                                                        [2]trafficPlot
	trafficMasks                                                        trafficMaskCache
	trafficShader                                                       *ebiten.Shader
	wallpaperOpen                                                       bool
	wallpaperAnim                                                       overlayMotion
	wallpaperLayer                                                      *ebiten.Image
	wallpaperHits                                                       []hit
	cardBackdrop                                                        *ebiten.Image
	cardBackdropStrength                                                float64
	cardBackdropDirty                                                   bool
	cardBackdropBuilds                                                  int
	subscriptionRainBuilds, metalMaterialBuilds                         int
	usageCache                                                          usageChartCache
	heroWaveOpacity                                                     sourceOpacityTween
	heroWaveInitialized                                                 bool
	popupScroll                                                         float64
	popupViewport                                                       rect
	popupHeight                                                         float64
	fields                                                              map[string]*editField
	focused                                                             string
	keyboardFocus, modalReturnFocus                                     string
	modalBefore                                                         string
	lastModal                                                           string
	diagnosticMode                                                      int
	diagnosticRows                                                      []diagnosticRow
	diagnosticScore                                                     string
	detailChanged                                                       float64
	check                                                               *visualCheck
	presentation                                                        *presentationCheck
	measure                                                             *runtimeCheck
	frames                                                              int
	baseBuilds, backgroundBuilds, informationBuilds                     int
	lastUptime                                                          int64
	controls                                                            map[string]*controlMotion
	chromeControls                                                      [4]chromeControlMotion
	chromeWallpaperLayer                                                *ebiten.Image
	hitClip                                                             rect
	modalAnim                                                           overlayMotion
	modalLayer                                                          *ebiten.Image
	modalHits                                                           []hit
	modalLayerDirty                                                     bool
	modalBackdropBuilds, modalLayerBuilds, nodeSheetLayoutBuilds        int
	nodeSheetContentBuilds                                              int
	nodeSheetLayout                                                     nodeSheetLayout
	nodeSheetBounds                                                     rect
	nodeSheetContent                                                    *ebiten.Image
	nodeSheetContentKey                                                 nodeSheetContentKey
	nodeSheetHits                                                       []hit
	backupDisabledLayer                                                 *ebiten.Image
	modalBackdrop, scrimBackdrop                                        *ebiten.Image
	scrimStage                                                          *ebiten.Image
	detailScroll, detailHeight                                          float64
	detailViewport                                                      rect
	blurShader                                                          *ebiten.Shader
	glassBackdrop                                                       *ebiten.Image
	glassBackdropDirty                                                  bool
	lensScratchA, lensScratchB                                          *ebiten.Image
	blurScratchA, blurScratchB                                          *ebiten.Image
	subscriptionCards                                                   []subscriptionPlacement
	dotShader                                                           *ebiten.Shader
	dotVertices                                                         []ebiten.Vertex
	dotIndices                                                          []uint32
	orbCanvas                                                           *ebiten.Image
	updateTick, drawTick                                                uint64
	transitionImage                                                     *ebiten.Image
	noticeVisible                                                       bool
	lastCaret                                                           int
	settingsCategory                                                    int
	settingsPosition, settingsVelocity, settingsElapsed, settingsTarget float64
	segments                                                            map[string]*segmentMotion
	switches                                                            map[string]*switchMotion
	subscriptionViewport                                                rect
	subscriptionListScroll, subscriptionListHeight                      float64
	groupViewport                                                       rect
	groupScroll, groupHeight                                            float64
	serviceViewport                                                     rect
	serviceScroll, serviceHeight                                        float64
	serviceLayout                                                       serviceSummaryCache
	subscriptionCounts                                                  map[string]int
	countsRevision                                                      uint64
	recordViewport, dashLogViewport                                     rect
	recordScroll, recordHeight, dashLogScroll, dashLogHeight            float64
	records                                                             map[string]*recordMotion
	recordLayouts                                                       map[string]recordLayout
	recordFirst                                                         string
	usageShader                                                         *ebiten.Shader
	usagePalette                                                        *ebiten.Image
	nodeInspectorOpen                                                   bool
	inspectorNode                                                       model.Node
	inspectorPrevious                                                   model.Node
	inspectorPreviousScroll                                             float64
	inspectorLayer, inspectorGhost                                      *ebiten.Image
	nodeStatus                                                          int
	nodeList                                                            nodeListLayoutCache
}

func New(dir string, options Options) (*Game, error) {
	if nativeVulkanAssetError != nil {
		return nil, nativeVulkanAssetError
	}
	// Windows resolves the local zone on the first calendar conversion.
	// Overlap that work with font loading instead of blocking a page change.
	zoneReady := make(chan struct{})
	go func() {
		defer close(zoneReady)
		time.Now().Zone()
	}()
	defer func() { <-zoneReady }()
	g := &Game{navElapsed: 1, settingsElapsed: 1, dir: dir, options: options, dirty: true, backgroundDirty: true, scale: 1, w: 1280, h: 800, diagnosticMode: 1, scenes: map[string]*subScene{}, masks: map[maskKey]*ebiten.Image{}, fields: map[string]*editField{}, controls: map[string]*controlMotion{}, segments: map[string]*segmentMotion{}, switches: map[string]*switchMotion{}, orb: newOrb()}
	var err error
	if g.fonts, err = loadFonts(); err != nil {
		return nil, fmt.Errorf("字体加载失败：%w", err)
	}
	compile := func(path string) (*ebiten.Shader, error) {
		b, e := resources.ReadFile(path)
		if e != nil {
			return nil, e
		}
		s, e := ebiten.NewVulkanShader(b)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", path, e)
		}
		return s, nil
	}
	if g.panelShader, err = compile("shaders/panel.kage"); err != nil {
		return nil, err
	}
	if g.switchShader, err = compile("shaders/focus-switch.kage"); err != nil {
		return nil, err
	}
	if g.sourceGlassShader, err = compile("shaders/source-glass.kage"); err != nil {
		return nil, err
	}
	if g.sourceCardPaintShader, err = compile("shaders/source-card-paint.kage"); err != nil {
		return nil, err
	}
	if g.usageShader, err = compile("shaders/usage-bar.kage"); err != nil {
		return nil, err
	}
	if g.trafficShader, err = compile("shaders/traffic.kage"); err != nil {
		return nil, err
	}
	if g.subscriptionRainShader, err = compile("shaders/subscription-rain.kage"); err != nil {
		return nil, err
	}
	if g.metalShader, err = compile("shaders/metal.kage"); err != nil {
		return nil, err
	}
	if g.maskShader, err = compile("shaders/mask.kage"); err != nil {
		return nil, err
	}
	if g.metalEffectShader, err = compile("shaders/metal-effect.kage"); err != nil {
		return nil, err
	}
	if g.reflectionShader, err = compile("shaders/metal-reflection.kage"); err != nil {
		return nil, err
	}
	g.metalSprites = map[metalSpriteKey]metalSprite{}
	g.metalBufferCache = map[[2]int]*metalBuffers{}
	if g.dotShader, err = compile("shaders/dots.kage"); err != nil {
		return nil, err
	}
	if g.blurShader, err = compile("shaders/blur.kage"); err != nil {
		return nil, err
	}
	if g.heroNative, err = newNativeHeroWaves(); err != nil {
		return nil, err
	}
	g.dotVertices = make([]ebiten.Vertex, 0, 180*40)
	g.dotIndices = make([]uint32, 0, 180*90)
	g.material = ebiten.NewImage(96, 96)
	g.icons = map[string]*ebiten.Image{}
	g.umbrella = nil
	if b, e := resources.ReadFile("assets/Rain-mark.png"); e == nil {
		if img, _, e := image.Decode(bytes.NewReader(b)); e == nil {
			g.mark = ebiten.NewImageFromImage(img)
			ebiten.SetWindowIcon([]image.Image{img})
		}
	}
	appearanceDir := dir
	if options.AppearanceDir != "" {
		if _, statErr := os.Stat(filepath.Join(dir, "appearance.json")); os.IsNotExist(statErr) {
			appearanceDir = options.AppearanceDir
		}
	}
	g.appearance, err = loadAppearance(appearanceDir)
	if err != nil {
		g.fonts.close()
		return nil, fmt.Errorf("外观配置无法读取，已保留原文件：%w", err)
	}
	var wallpaperErr error
	if g.appearance.Wallpaper != "" {
		if img, e := decodeWallpaper(filepath.Join(appearanceDir, "wallpapers", g.appearance.Wallpaper)); e == nil {
			g.wallpaper = newWallpaperImage(img)
		} else {
			wallpaperErr = e
		}
	}
	// Copy the supplied appearance once. Subsequent launches must read the user's
	// saved choices, including removal of the original reference wallpaper.
	if appearanceDir != dir && !options.Check && !options.Measure && !options.StabilityCheck && !options.StartupCheck {
		if err = seedAppearance(dir, appearanceDir, g.appearance); err != nil {
			return nil, err
		}
	}
	if g.appearance.Collapsed {
		g.rail.value, g.rail.target = 1, 1
	}
	if options.StabilityCheck {
		g.controller = client.NewReadOnly(dir)
	} else {
		g.controller = client.New(dir, options.Check || options.Preview || options.Measure)
	}
	if err := g.controller.LoadError(); err != nil {
		g.Close()
		return nil, fmt.Errorf("读取 Rain 配置失败，已保留原文件：%w", err)
	}
	if !g.automated() && !options.Preview {
		if err := g.controller.VerifyLoadedState(); err != nil {
			g.Close()
			return nil, fmt.Errorf("启动期间配置发生变化，已停止打开以保护原数据：%w", err)
		}
		g.controller.RecoverNetworkOnStartup()
	}
	if wallpaperErr != nil {
		g.controller.LogDetail("壁纸读取失败，已保留外观配置：" + wallpaperErr.Error())
		g.controller.Notice("壁纸无法读取，可重新导入或移除", false)
	}
	g.controller.Poll()
	g.view = g.controller.View()
	if options.StartupCheck {
		g.startup, err = newStartupCheck(g)
		if err != nil {
			g.Close()
			return nil, err
		}
	}
	if options.PresentationCheck {
		g.presentation = newPresentationCheck(g)
	} else if options.Check {
		g.check = newVisualCheck(g)
		if options.SubscriptionCheck {
			g.check.subscriptionSteps(g)
		}
		if options.ShellCheck {
			g.check.shellSteps(g)
		}
		if options.TelemetryCheck {
			g.check.telemetrySteps(g)
		}
		if options.ControlsCheck {
			if options.GlassControlsCheck {
				g.check.glassControlSteps(g)
			} else {
				g.check.controlsSteps(g)
			}
		}
		if options.ThemeCheck {
			g.check.themeSteps(g)
		}
		if options.MotionCheck {
			g.check.motionSteps(g)
		}
		if options.OverlayCheck {
			g.check.overlaySteps(g)
		}
		if options.UsageCheck {
			g.check.usageSteps(g)
		}
		if options.DisclosureCheck {
			g.check.disclosureSteps(g)
		}
		if options.HeroCheck {
			g.check.heroSteps(g)
		}
		if options.MemoryCheck {
			g.check.memorySteps(g)
		}
		if options.ResourceCheck {
			g.check.resourceSteps(g)
		}
		if options.ConnectionCheck {
			g.check.connectionSteps(g)
		}
		if options.GeometryCheck {
			g.check.geometrySteps(g)
		}
	} else if options.Measure {
		newVisualCheck(g)
		g.setPage(2)
		if options.MeasureScene == "overview" {
			g.setPage(0)
		}
		g.measure = &runtimeCheck{start: time.Now(), scene: options.MeasureScene}
	} else if options.StabilityCheck && options.StabilitySeconds > 0 {
		g.measure = &runtimeCheck{start: time.Now(), scene: "saved-stability"}
	} else if options.Preview {
		if err := g.controller.PreviewState(isolatedVisualState(false)); err != nil {
			return nil, err
		}
		g.controller.Poll()
		g.view = g.controller.View()
	}
	return g, nil
}
func (g *Game) Close() {
	g.closeDiagnostics()
	g.closeMaintenance()
	if g.tray != nil {
		g.tray.Close()
		g.tray = nil
	}
	g.releaseChromeWallpaperLayer()
	g.releaseGlassBackdrop()
	for _, img := range []*ebiten.Image{g.base, g.backdrop, g.blurScratchA, g.blurScratchB, g.material, g.wallpaper, g.mark, g.usagePalette} {
		if img != nil {
			img.Dispose()
		}
	}
	g.releaseShadowAssets()
	g.releaseOverview()
	g.heroNative.close()
	g.releaseModalForeground()
	for _, img := range g.icons {
		if img != nil {
			img.Dispose()
		}
	}
	g.icons, g.umbrella = nil, nil
	for _, img := range []*ebiten.Image{g.trafficFill, g.trafficLine} {
		if img != nil {
			img.Dispose()
		}
	}
	g.releaseTextShadows()
	g.releaseSourceGlyphs()
	g.cacheEvictionScratch = nil
	for _, scene := range g.scenes {
		if scene.information != nil {
			scene.information.Dispose()
			scene.releaseInfoParts()
		}
	}
	for _, img := range []*ebiten.Image{g.wallpaperLayer, g.cardBackdrop} {
		if img != nil {
			img.Dispose()
		}
	}
	if g.backupDisabledLayer != nil {
		g.backupDisabledLayer.Dispose()
	}
	g.releaseNodeSheetContent()
	if g.heroContent != nil {
		g.heroContent.Dispose()
	}
	g.releaseModalBackdrop()
	if g.lensScratchA != nil {
		g.lensScratchA.Dispose()
		g.lensScratchB.Dispose()
	}
	if g.choiceLayer != nil {
		g.choiceLayer.Dispose()
	}
	if g.switchBackdrop != nil {
		g.switchBackdrop.Dispose()
	}
	for i := range g.trafficPlots {
		if g.trafficPlots[i].image != nil {
			g.trafficPlots[i].image.Dispose()
		}
	}
	g.blur()
	g.controller.Close()
	g.fonts.close()
	g.disposeMetal()
	if g.subscriptionPressLayer != nil {
		g.subscriptionPressLayer.Dispose()
	}
	if g.transitionImage != nil {
		g.transitionImage.Dispose()
	}
	if g.inspectorLayer != nil {
		g.inspectorLayer.Dispose()
		g.inspectorGhost.Dispose()
	}
	for _, shader := range []*ebiten.Shader{g.panelShader, g.switchShader, g.sourceGlassShader, g.sourceCardPaintShader, g.usageShader, g.trafficShader, g.subscriptionRainShader, g.metalShader, g.maskShader, g.metalEffectShader, g.reflectionShader, g.dotShader, g.blurShader} {
		if shader != nil {
			shader.Dispose()
		}
	}
}
func Run(dir string, options Options) error {
	if options.PresentationCheck && (!options.Check || options.Measure || options.Preview) {
		return fmt.Errorf("presentation check requires isolated check mode")
	}
	if options.MeasurePresentation && (!options.Measure || options.Check || options.Preview) {
		return fmt.Errorf("presentation measurement requires isolated performance mode")
	}
	ebiten.SetVulkanHiddenPresentationForTesting(options.PresentationCheck || options.MeasurePresentation)
	ebiten.SetWindowTitle("Rain")
	ebiten.SetWindowSize(1280, 800)
	ebiten.SetWindowSizeLimits(900, 600, -1, -1)
	ebiten.SetWindowDecorated(false)
	ebiten.SetWindowResizingMode(ebiten.WindowResizingModeEnabled)
	ebiten.SetWindowClosingHandled(true)
	ebiten.SetRunnableOnUnfocused(true)
	ebiten.SetScreenClearedEveryFrame(false)
	ebiten.SetTPS(60)
	if options.Check || options.Measure || options.StabilityCheck || options.StartupCheck || options.StartInTray {
		hideAutomatedWindow()
	} else {
		ebiten.SetWindowVisible(true)
	}
	g, err := New(dir, options)
	if err != nil {
		return err
	}
	defer g.Close()
	if !g.automated() && !options.Preview {
		icon, readErr := resources.ReadFile("assets/Rain.ico")
		if readErr != nil {
			return readErr
		}
		g.tray, err = platform.NewTray(icon)
		if err != nil {
			return err
		}
	}
	// Use the native Vulkan renderer explicitly; missing GPU/shader assets
	// are errors, never an implicit fallback to another graphics API.
	if !g.automated() && !options.Preview {
		if err := writeStartupEvidence(g); err != nil {
			g.controller.LogDetail("启动记录未保存：" + err.Error())
		}
	}
	err = ebiten.RunGameWithOptions(g, &ebiten.RunGameOptions{ScreenTransparent: true, GraphicsLibrary: ebiten.GraphicsLibraryVulkan, InitUnfocused: true, SkipTaskbar: options.Check || options.Measure || options.StabilityCheck || options.StartupCheck})
	if g.startup != nil {
		return g.startup.finish(g, err)
	}
	if g.presentation != nil {
		return g.presentation.finish(g, err)
	}
	if err == nil && g.check != nil && len(g.check.failures) > 0 {
		return fmt.Errorf("isolated UI check failed: %s", g.check.failures[0])
	}
	return err
}
func (g *Game) LayoutF(outsideWidth, outsideHeight float64) (float64, float64) {
	scale := ebiten.Monitor().DeviceScaleFactor()
	if g.options.Check && g.options.CheckScale >= 1 && g.options.CheckScale <= 2 {
		scale = g.options.CheckScale
	}
	if scale < 1 {
		scale = 1
	}
	if outsideWidth != g.w || outsideHeight != g.h || g.scale != scale {
		g.w, g.h, g.scale = outsideWidth, outsideHeight, scale
		g.dirty, g.backgroundDirty = true, true
		g.modalLayerDirty = true
	}
	return math.Ceil(outsideWidth * scale), math.Ceil(outsideHeight * scale)
}
func (g *Game) Layout(w, h int) (int, int) {
	return int(float64(w) * g.scale), int(float64(h) * g.scale)
}
func (g *Game) setPage(page int) {
	if page == g.page {
		return
	}
	if g.measure != nil {
		g.measure.navigation.request(g.page, page, time.Now())
	}
	if g.transitionImage != nil {
		g.transitionImage.Dispose()
		g.transitionImage = nil
	}
	g.releasePageShadows(g.page)
	if g.page == 1 {
		g.nodeList = nodeListLayoutCache{}
	}
	if g.page == 0 {
		g.releaseOverview()
	}
	if g.page == 2 {
		g.disposeMetal()
		g.releaseSubscriptionCardShadow()
		if g.subscriptionPressLayer != nil {
			g.subscriptionPressLayer.Dispose()
			g.subscriptionPressLayer = nil
		}
		for _, scene := range g.scenes {
			if scene.information != nil {
				scene.information.Dispose()
				scene.releaseInfoParts()
				scene.information = nil
				scene.informationHits = nil
			}
		}
	}
	g.blur()
	g.choice = nil
	g.page = page
	g.pageElapsed = 0
	g.navTarget, g.navElapsed = float64(page), 0
	g.dirty = true
	g.wallpaperOpen = false
}
func (g *Game) Update() error {
	g.updateTick++
	if g.options.StabilityCheck || g.options.StartupCheck {
		if g.updateTick%60 == 0 {
			g.setPage(int(g.updateTick/60) % len(pageNames))
		}
		if g.options.StartupCheck && g.updateTick%60 == 45 {
			// A static page has already stopped repainting after entry. Request
			// one settled test frame; normal operation retains its idle cache.
			g.dirty = true
		}
		if g.updateTick >= 360 && (!g.options.StabilityCheck || g.options.StabilitySeconds == 0) {
			return ebiten.Termination
		}
	}
	if g.heroNativeErr != nil {
		return fmt.Errorf("native overview waves: %w", g.heroNativeErr)
	}
	g.pumpTrayEvents()
	g.pollMaintenance()
	if ebiten.IsWindowBeingClosed() {
		g.requestWindowClose()
	}
	if g.quit {
		return ebiten.Termination
	}
	now := time.Now()
	g.pollVisualPreferences(now)
	// Ebitengine already schedules fixed ticks, including catch-up ticks.
	// Wall time between callbacks is not a simulation step: catch-up callbacks
	// can be adjacent, alternating near-zero motion with a large jump.
	dt := 1.0 / float64(ebiten.TPS())
	suspended := g.testSuspended || !g.automated() && (ebiten.IsWindowMinimized() || !ebiten.IsWindowVisible())
	g.controller.SetMemoryVisible(g.needsMemorySample(suspended))
	if g.controller.Poll() {
		next := g.controller.View()
		if g.measure != nil {
			g.measure.applyScenario(&next)
		}
		if g.check != nil && (g.options.UsageCheck || g.options.HeroCheck || g.options.ConnectivityCheck || g.options.OverlayCheck) && g.check.usageStatus != nil {
			// Keep explicitly isolated status fixtures through unrelated memory
			// and log publications. Never used by ordinary or network operation.
			next.Status, next.Exit = g.check.usageStatus.Status, g.check.usageStatus.Exit
		}
		if g.check != nil && g.options.TelemetryCheck {
			g.check.applyTelemetryFixture(&next)
		}
		if g.check != nil && g.options.UsageCheck && g.check.feedbackFixture != nil {
			next.SubscriptionResults = g.check.feedbackFixture
		}
		g.acceptView(next)
		g.view = next
	}
	if !g.automated() {
		g.controller.Tick(now)
	}
	g.pollDiagnostics()
	if suspended {
		g.minimized = true
		if g.check != nil {
			return g.check.update(g, 0)
		}
		if g.measure != nil {
			g.measure.update(g)
		}
		return nil
	}
	if g.minimized {
		g.minimized = false
		g.dirty = true
		dt = 0
	}
	if g.page == 2 && g.usageCache.valid && g.usageCache.date != now.Format("2006-01-02") {
		g.dirty = true
	}
	g.clock += dt
	if g.choice == nil && g.choiceLayer != nil {
		g.choiceLayer.Dispose()
		g.choiceLayer = nil
	}
	g.stepOperations(dt)
	g.pageElapsed += dt
	if g.pageElapsed < .28 {
		g.invalidatePageEntryMotion()
	}
	g.detailChanged += dt
	if g.detailChanged >= .19 && g.inspectorLayer != nil {
		g.inspectorLayer.Dispose()
		g.inspectorGhost.Dispose()
		g.inspectorLayer, g.inspectorGhost = nil, nil
		g.inspectorCached = false
		g.inspectorHits = nil
	}
	for _, m := range g.records {
		if m.step(dt) {
			g.dirty = true
		}
	}
	for _, s := range g.segments {
		if s.step(dt) {
			g.dirty = true
		}
	}
	for _, s := range g.switches {
		if s.step(dt) || (s.pending && s.seenBuild == g.baseBuilds) {
			g.dirty = true
		}
	}
	if g.settingsTarget != float64(g.settingsCategory) {
		g.settingsTarget = float64(g.settingsCategory)
		g.settingsElapsed = 0
	}
	if stepVerticalSlider(&g.settingsPosition, &g.settingsVelocity, g.settingsTarget, &g.settingsElapsed, dt) {
		g.dirty = true
	}
	if g.page == 0 && g.view.Status.Phase == kernel.Running {
		second := now.Unix()
		if second != g.lastUptime {
			g.lastUptime = second
			copy := g.connectionCopyLayout(g.heroBounds.w)
			if max(184, 14+copy.ipHeight+10+copy.metaHeight+14) != g.heroBounds.h {
				g.dirty = true
			} else {
				g.overview.heroDirty = true
			}
			g.pointerDirty = true
		}
	}
	visible := now.Before(g.view.NoticeUntil)
	if visible != g.noticeVisible {
		g.noticeVisible = visible
		g.dirty = true
	}
	if g.focused != "" && int(g.clock*2) != g.lastCaret {
		g.lastCaret = int(g.clock * 2)
		g.dirty = true
	}
	if g.page == 1 && g.detailChanged < .27 {
		g.dirty = true
	}
	g.stepChromeControls(dt)
	for id, c := range g.controls {
		h, p := 0.0, 0.0
		if g.hovered == id {
			h = 1
		}
		if g.pressed == id {
			p = 1
		}
		before, beforeP := c.hover, c.press
		c.hover = mix(c.hover, h, 1-math.Exp(-dt*18))
		c.press = mix(c.press, p, 1-math.Exp(-dt*24))
		if math.Abs(c.hover-h) < .002 {
			c.hover = h
		}
		if math.Abs(c.press-p) < .002 {
			c.press = p
		}
		if before != c.hover || beforeP != c.press {
			g.dirty = true
		}
	}
	g.modalAnim.step(dt)
	if g.modalAnim.value == 0 && g.modalLayer != nil {
		g.releaseNodeSheetContent()
		if g.backupDisabledLayer != nil {
			g.backupDisabledLayer.Dispose()
			g.backupDisabledLayer = nil
		}
		g.modalLayer.Dispose()
		g.modalLayer = nil
		g.releaseModalBackdrop()
		g.releaseModalForeground()
		g.releasePopoverShadowIfIdle()
		g.dirty = true
	}
	if g.transitionImage != nil && g.pageElapsed >= .28 {
		g.transitionImage.Dispose()
		g.transitionImage = nil
		g.entryHits = g.entryHits[:0]
		g.dirty = true
	}
	oldRail := g.rail.value
	g.rail.step(dt)
	if oldRail != g.rail.value {
		g.dirty = true
	}
	if stepVerticalSlider(&g.navAt, &g.navVelocity, g.navTarget, &g.navElapsed, dt) {
		g.invalidatePageEntryMotion()
	}
	choiceConsumed := false
	if !g.automated() {
		mx, my := ebiten.CursorPositionF()
		oldX, oldY, oldPointer := g.mouseX, g.mouseY, g.pointerActive
		g.mouseX, g.mouseY = mx/g.scale, my/g.scale
		inside := (rect{0, 0, g.w, g.h}).contains(g.mouseX, g.mouseY)
		if !ebiten.IsFocused() || !inside {
			g.pointerActive = false
		} else if oldX != g.mouseX || oldY != g.mouseY {
			g.pointerActive = true
		}
		if oldPointer != g.pointerActive || g.pointerActive && (oldX != g.mouseX || oldY != g.mouseY) {
			g.pointerDirty = true
		}
		choiceConsumed = g.updateChoice(dt)
		g.processInput(dt, choiceConsumed)
	} else if g.choice != nil {
		// Advance scripted overlays without listening to the user's keyboard.
		g.choice.elapsed += dt
	}
	g.recordDetailedUIError()
	g.stepWallpaper(dt)
	g.stepConnectionMotion()
	if g.page == 0 {
		if !g.reducedMotion() && g.heroBounds.intersects(g.content) && g.connectionWavesRunning() {
			g.heroWaveClock += dt
		}
		g.stepHeroWave(dt)
		if g.orbRect.inset(-40).intersects(g.content) && (!g.reducedMotion() || g.orb.state == "thinking" || g.orb.state == "error" || g.orb.clock-g.orb.changed < .9) {
			interactive := g.view.Status.Phase != kernel.Starting && g.view.Status.Phase != kernel.Stopping && g.orb.state == "idle"
			g.orb.step(dt, g.mouseX-g.orbRect.x-g.orbRect.w/2, g.mouseY-g.orbRect.y-g.orbRect.h/2, interactive && g.pointerActive && g.orbRect.contains(g.mouseX, g.mouseY))
		}
	}
	if g.page == 2 {
		for _, s := range g.view.State.Subscriptions {
			scene := g.scene(s.ID)
			before := scene.value
			if scene.stepFeedback(g.view.SubscriptionResults[s.ID], now, dt) {
				g.dirty = true
			}
			motionDT := dt
			if g.reducedMotion() {
				motionDT = 0
			}
			scene.advanceMotion(motionDT, g.subscriptionViewport)
			if !g.automated() && scene.value == 1 && scene.r.intersects(g.subscriptionViewport) {
				if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) && scene.updateBounds.contains(g.mouseX, g.mouseY) {
					scene.bend.pressed = true
				}
				if !ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
					scene.bend.pressed = false
				}
				scene.bend.step(dt, scene.updateBounds, g.mouseX, g.mouseY, g.pointerActive && g.view.Modal == "", scene.bend.pressed)
			} else {
				scene.bend = metalBend{}
			}
			if before != scene.value {
				g.dirty = true
			}
		}
	}
	if g.view.Modal != g.modalBefore {
		g.choice = nil
		if g.view.Modal != "" {
			g.lastModal = g.view.Modal
		}
		g.releaseModalForeground()
		if g.view.Modal != "" {
			g.modalReturnFocus = g.keyboardFocus
			g.keyboardFocus = ""
		} else {
			g.keyboardFocus = g.modalReturnFocus
		}
		g.blur()
		g.modalBefore = g.view.Modal
		g.modalLayerDirty = true
		g.dirty = true
		g.popupScroll = 0
		if g.view.Modal != "" {
			g.modalAnim.kind = g.view.Modal
			g.modalAnim.to(1)
			if g.view.Modal != "nodeSheet" {
				g.releaseNodeSheetContent()
			}
		} else {
			g.modalAnim.to(0)
		}
	}
	if !g.automated() && g.focused != "" && g.choice == nil && !choiceConsumed {
		g.updateEditor()
	}
	if g.reducedMotion() {
		g.settleReducedMotion()
	}
	if g.check != nil {
		return g.check.update(g, dt)
	}
	if g.presentation != nil {
		return g.presentation.update(g)
	}
	if g.measure != nil {
		g.measure.update(g)
	}
	return nil
}
func (g *Game) scene(id string) *subScene {
	if g.scenes == nil {
		g.scenes = map[string]*subScene{}
	}
	if s := g.scenes[id]; s != nil {
		return s
	}
	s := &subScene{}
	g.scenes[id] = s
	return s
}
func (g *Game) processInput(dt float64, choiceConsumed bool) {
	hovered := ""
	for i := len(g.hits) - 1; i >= 0; i-- {
		h := g.hits[i]
		if h.r.contains(g.mouseX, g.mouseY) {
			hovered = h.id
			break
		}
	}
	if hovered != g.hovered {
		g.hovered = hovered
		g.dirty = true
	}
	if hovered != "" {
		ebiten.SetCursorShape(ebiten.CursorShapePointer)
	} else {
		ebiten.SetCursorShape(ebiten.CursorShapeDefault)
	}
	if inpututil.IsMouseButtonJustPressed(ebiten.MouseButtonLeft) {
		g.keyboardFocus = ""
		g.pressed = hovered
		g.dirty = true
		if hovered == "drag" {
			g.drag = true
			g.dragX, g.dragY = ebiten.CursorPosition()
			g.windowX, g.windowY = ebiten.WindowPosition()
		}
		if strings.HasPrefix(hovered, "field") {
			for _, h := range g.hits {
				if h.id == hovered && h.action != nil {
					h.action()
					break
				}
			}
		} else {
			g.blur()
		}
		if hovered == "" {
			g.blur()
			if g.wallpaperOpen {
				g.wallpaperOpen = false
				g.dirty = true
			}
		}
	}
	if g.drag && ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		mx, my := ebiten.CursorPosition()
		wx, wy := ebiten.WindowPosition()
		ebiten.SetWindowPosition(wx+int(float64(mx-g.dragX)/g.scale), wy+int(float64(my-g.dragY)/g.scale))
	}
	if g.wallpaperOpen && ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		if index, ok := wallpaperSliderIndex(g.pressed); ok {
			g.setWallpaperSlider(index)
		}
	}
	if strings.HasPrefix(g.pressed, "field") && ebiten.IsMouseButtonPressed(ebiten.MouseButtonLeft) {
		if f := g.fields[g.focused]; f != nil {
			g.dragEditor(f)
		}
	}
	if inpututil.IsMouseButtonJustReleased(ebiten.MouseButtonLeft) {
		if _, ok := wallpaperSliderIndex(g.pressed); g.wallpaperOpen && ok {
			g.saveAppearance()
		}
		if g.pressed == hovered && hovered != "" && !strings.HasPrefix(hovered, "field") {
			for i := len(g.hits) - 1; i >= 0; i-- {
				h := g.hits[i]
				if h.id == hovered {
					if h.action != nil {
						h.action()
					}
					break
				}
			}
		}
		g.pressed = ""
		g.drag = false
		g.dirty = true
	}
	_, wheel := ebiten.Wheel()
	if wheel != 0 {
		scrollChanged := true
		if g.choice != nil {
			g.choice.scroll = max(0, g.choice.scroll-wheel*38)
		} else if g.view.Modal != "" {
			scrollChanged = g.scrollPopup(wheel)
		} else if g.wallpaperOpen {
			// Do not scroll the page through the wallpaper popover.
		} else if g.page == 1 && g.w <= 920 && g.nodeInspectorOpen {
			if g.detailViewport.contains(g.mouseX, g.mouseY) {
				g.detailScroll = clamp(g.detailScroll-wheel*38, 0, max(0, g.detailHeight-g.detailViewport.h))
			}
		} else if g.page == 0 && g.serviceViewport.contains(g.mouseX, g.mouseY) {
			scrollChanged = g.scrollServiceSummary(wheel)
		} else if g.page == 0 && g.groupViewport.contains(g.mouseX, g.mouseY) {
			g.groupScroll = clamp(g.groupScroll-wheel*38, 0, max(0, g.groupHeight-g.groupViewport.h))
		} else if g.page == 0 && g.dashLogViewport.contains(g.mouseX, g.mouseY) {
			g.dashLogScroll = clamp(g.dashLogScroll-wheel*38, 0, max(0, g.dashLogHeight-g.dashLogViewport.h))
		} else if g.page == 1 && g.detailViewport.contains(g.mouseX, g.mouseY) {
			g.detailScroll = clamp(g.detailScroll-wheel*38, 0, max(0, g.detailHeight-g.detailViewport.h))
		} else if g.page == 2 && g.recordViewport.contains(g.mouseX, g.mouseY) {
			g.recordScroll = clamp(g.recordScroll-wheel*38, 0, max(0, g.recordHeight-g.recordViewport.h))
		} else if g.page == 2 && g.w > 1160 && g.subscriptionViewport.contains(g.mouseX, g.mouseY) {
			g.subscriptionListScroll = clamp(g.subscriptionListScroll-wheel*38, 0, max(0, g.subscriptionListHeight-g.subscriptionViewport.h))
		} else if g.content.contains(g.mouseX, g.mouseY) {
			g.scroll[g.page] = clamp(g.scroll[g.page]-wheel*42, 0, max(0, g.totalHeight-g.content.h))
		}
		if scrollChanged {
			g.dirty = true
		}
	}
	if !choiceConsumed && inpututil.IsKeyJustPressed(ebiten.KeyEscape) {
		if g.choice != nil {
			g.choice = nil
		} else if g.view.Modal != "" {
			g.controller.CloseModal()
		} else {
			g.wallpaperOpen = false
			g.nodeInspectorOpen = false
		}
		g.blur()
		g.dirty = true
	}
	if !choiceConsumed && g.choice == nil {
		g.updateKeyboard()
	}
}
func (g *Game) addHit(id string, r rect, action func()) {
	if g.hitClip.w > 0 {
		c := g.hitClip
		x, y := max(r.x, c.x), max(r.y, c.y)
		r = rect{x, y, min(r.x+r.w, c.x+c.w) - x, min(r.y+r.h, c.y+c.h) - y}
		if r.w <= 0 || r.h <= 0 {
			return
		}
	}
	g.hits = append(g.hits, hit{id: id, r: r, action: action})
}
func (g *Game) Draw(screen *ebiten.Image) {
	if g.testSuspended || !g.automated() && ebiten.IsWindowMinimized() {
		return
	}
	animated := g.hasVisibleAnimation()
	if !g.dirty && !g.pointerDirty && g.drawTick == g.updateTick {
		return
	}
	if !g.dirty && !g.pointerDirty && !animated && g.check == nil {
		return
	}
	if g.measure != nil {
		g.measure.draw(g)
		defer g.measure.drawComplete()
	}
	g.frames++
	g.cacheFrameStart = g.cacheClock + 1
	defer g.trimImageCaches()
	g.drawTick = g.updateTick
	w, h := screen.Bounds().Dx(), screen.Bounds().Dy()
	if g.base == nil || g.base.Bounds().Dx() != w || g.base.Bounds().Dy() != h {
		if g.base != nil {
			g.base.Dispose()
			if g.backdrop != nil {
				g.backdrop.Dispose()
				g.backdrop = nil
			}
			g.releaseGlassBackdrop()
			if g.blurScratchA != nil {
				g.blurScratchA.Dispose()
				g.blurScratchB.Dispose()
				g.blurScratchA, g.blurScratchB = nil, nil
			}
		}
		g.base = newRenderSurface(image.Rect(0, 0, w, h))
		g.backgroundDirty, g.dirty = true, true
	}
	if g.wallpaper == nil {
		if g.backdrop != nil {
			g.backdrop.Dispose()
			g.backdrop = nil
			g.backgroundDirty = true
		}
	} else if g.backdrop == nil || g.backdrop.Bounds().Dx() != w || g.backdrop.Bounds().Dy() != h {
		if g.backdrop != nil {
			g.backdrop.Dispose()
		}
		g.backdrop = newRenderSurface(image.Rect(0, 0, w, h))
		g.backgroundDirty = true
	}
	if g.backgroundDirty {
		g.drawBackdrop()
		g.backgroundDirty = false
	}
	g.prepareCardBackdrop()
	g.preparePopoverBackdrop()
	defer g.releaseUnusedBlurScratch()
	// A paused CSS wave does not change with the still-moving connection orb.
	// Bake it into the existing page image, and rebuild exactly at the boundary
	// between live opacity/transform motion and the settled paused state.
	if g.page == 0 && g.heroWaveBaked != g.heroWaveStatic() {
		g.dirty = true
	}
	rebuilt := g.dirty || g.entryChromeDirty
	modalContentChanged := g.dirty || g.modalLayerDirty
	pointerChanged := g.pointerDirty
	// Reuse the settled layout. On a rebuild drawSubscriptionHeader first
	// computes the new viewport, so offscreen cards never trigger readback.
	if g.page == 2 && !g.dirty {
		g.prepareSubscriptionMaterial()
	}
	if g.dirty || g.entryChromeDirty {
		pageChanged := g.dirty || g.page == 0
		g.baseBuilds++
		g.base.Clear()
		g.hits = g.hits[:0]
		g.hitClip = rect{}
		g.drawChrome(g.base)
		chromeHits := len(g.hits)
		if !pageChanged {
			g.hits = append(g.hits, g.entryHits...)
		} else {
			g.pageContentBuilds++
			pageTarget := g.base
			if g.pageElapsed < .28 {
				if g.transitionImage == nil || g.transitionImage.Bounds().Size() != g.base.Bounds().Size() {
					if g.transitionImage != nil {
						g.transitionImage.Dispose()
					}
					g.transitionImage = newRenderSurface(image.Rect(0, 0, w, h))
				}
				g.transitionImage.Clear()
				pageTarget = g.transitionImage
			}
			g.hitClip = g.content
			g.pagePaintTarget = pageTarget
			switch g.page {
			case 0:
				g.drawOverview(pageTarget)
			case 1:
				g.drawNodes(pageTarget)
			case 2:
				g.drawSubscriptionHeader(pageTarget)
			case 3:
				g.drawLogs(pageTarget)
			case 4:
				g.drawSettings(pageTarget)
			}
			g.pagePaintTarget = nil
			if g.staticPageEntry() {
				g.entryHits = append(g.entryHits[:0], g.hits[chromeHits:]...)
			}
		}
		g.baseHits = append(g.baseHits[:0], g.hits...)
		g.hitClip = rect{}
		g.dirty = false
		g.entryChromeDirty = false
	}
	g.hits = append(g.hits[:0], g.baseHits...)
	screen.Clear()
	screen.DrawImage(g.base, nil)
	if g.page == 2 {
		if g.pageElapsed < .28 {
			g.drawSubscriptions(g.transitionImage)
		} else {
			g.drawSubscriptions(screen)
		}
	}
	if g.page == 0 {
		target := screen
		if g.pageElapsed < .28 {
			target = g.transitionImage
		}
		g.drawOverviewData(target)
		g.drawHeroLayers(target)
		g.drawOrb(target)
	}
	if g.page == 4 {
		target := screen
		if g.pageElapsed < .28 {
			target = g.transitionImage
		}
		g.drawSettingsOperations(target)
	}
	g.pointerDirty = false
	if g.pageElapsed < .28 {
		g.drawPageEntry(screen)
	}
	if g.wallpaperOpen || g.wallpaperAnim.value > 0 {
		g.drawWallpaperOverlay(screen, rebuilt)
	}
	if g.view.Modal != "" {
		g.hits = g.hits[:0]
		// Do not sample a stationary page again just because the overlay's
		// compositor transform advances. A visible orb/rain/metal/wave still updates.
		backdropChanged := g.modalBackdrop == nil || rebuilt || pointerChanged || g.pageElapsed < .28 || g.movingModalBackground()
		if backdropChanged {
			g.prepareModalBackdrop(screen)
		}
		if g.modalLayer == nil || g.modalLayer.Bounds().Size() != screen.Bounds().Size() {
			if g.modalLayer != nil {
				g.modalLayer.Dispose()
			}
			g.modalLayer = newRenderSurface(image.Rect(0, 0, w, h))
			g.modalLayerDirty = true
		}
		if g.lastModal == "nodeSheet" {
			if backdropChanged || modalContentChanged {
				g.modalLayer.Clear()
				g.drawModal(g.modalLayer)
				g.modalHits = append(g.modalHits[:0], g.hits...)
				g.modalLayerBuilds++
			} else {
				g.hits = append(g.hits, g.modalHits...)
			}
			g.modalLayerDirty = false
		} else {
			if g.modalForeground == nil || modalContentChanged {
				g.modalForegroundBuilds++
				g.modalLayer.Clear()
				g.modalLenses = g.modalLenses[:0]
				g.paintingModal = true
				g.drawModal(g.modalLayer)
				g.paintingModal = false
				g.modalForegroundHits = append(g.modalForegroundHits[:0], g.hits...)
				bounds := pixelBounds(g.modalSurface.inset(-80), g.scale).Intersect(screen.Bounds())
				if g.modalForeground == nil || g.modalForeground.Bounds() != bounds {
					if g.modalForeground != nil {
						g.modalForeground.Dispose()
					}
					g.modalForeground = ebiten.NewImageWithOptions(bounds, nil)
				}
				g.modalForeground.Clear()
				g.modalForeground.DrawImage(g.modalLayer, nil)
				g.modalLayerDirty = true
			}
			if backdropChanged || g.modalLayerDirty {
				g.modalLayer.Clear()
				g.modalGlass(g.modalLayer, g.modalSurface, 24)
				for _, lens := range g.modalLenses {
					g.lens(g.modalLayer, lens.r, lens.radius, lens.mode)
				}
				op := &ebiten.DrawImageOptions{}
				op.GeoM.Translate(float64(g.modalForeground.Bounds().Min.X), float64(g.modalForeground.Bounds().Min.Y))
				g.modalLayer.DrawImage(g.modalForeground, op)
				g.modalLayerDirty = false
				g.modalLayerBuilds++
			}
			g.hits = append(g.hits[:0], g.modalForegroundHits...)
		}

	}
	if g.modalLayer != nil && g.modalAnim.value > 0 {
		g.drawModalScrim(screen)
		if g.view.Modal == "" {
			g.hits = g.hits[:0]
		}
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		pose := g.overlayPose()
		op.ColorScale.ScaleAlpha(float32(pose.opacity))
		s := pose.scale
		op.GeoM.Scale(s, s)
		op.GeoM.Translate(float64(w)*(1-s)/2, float64(h)*(1-s)/2)
		op.GeoM.Translate(pose.x*g.scale, pose.y*g.scale)
		if g.view.Modal != "" {
			// Pointer and keyboard targets follow the presented sheet, rather
			// than responding in its final position while it is still sliding.
			for i := range g.hits {
				if g.hits[i].id != "modalDismiss" {
					g.hits[i].r = scaleRectAtWindow(g.hits[i].r, s, g.w, g.h)
					g.hits[i].r.x += pose.x
					g.hits[i].r.y += pose.y
				}
			}
		}
		screen.DrawImage(g.modalLayer, op)
	}
	if g.check != nil && g.options.DisclosureCheck {
		g.check.trackDisclosureFrame(g)
	}
	if time.Now().Before(g.view.NoticeUntil) {
		g.drawNotice(screen)
	}
	if g.choice != nil {
		g.drawChoice(screen)
	}
	g.drawKeyboardFocus(screen)
	if g.check != nil {
		g.check.capture(g, screen)
	}
	if g.startup != nil {
		g.startup.capture(g, screen)
	}
}
func (g *Game) drawBackdrop() {
	g.backgroundBuilds++
	if g.backdrop == nil {
		g.cardBackdropDirty = true
		g.glassBackdropDirty = true
		return
	}
	g.backdrop.Clear()
	if g.wallpaper != nil {
		sw, sh := float64(g.wallpaper.Bounds().Dx()), float64(g.wallpaper.Bounds().Dy())
		w, h := float64(g.backdrop.Bounds().Dx()), float64(g.backdrop.Bounds().Dy())
		// Production .wallpaper-img has inset:-16px before background-size:cover.
		s := max((w+32*g.scale)/sw, (h+32*g.scale)/sh)
		op := &ebiten.DrawImageOptions{Filter: ebiten.FilterLinear}
		op.GeoM.Scale(s, s)
		op.GeoM.Translate((w-sw*s)/2, (h-sh*s)/2)
		g.backdrop.DrawImage(g.wallpaper, op)
		g.panel(g.backdrop, rect{0, 0, g.w, g.h}, 0, color.NRGBA{0, 0, 0, uint8(g.appearance.Dim * 255)}, 0)
	}
	g.cardBackdropDirty = true
	g.glassBackdropDirty = true
}
func (g *Game) saveAppearance() {
	g.dirty = true
	if g.options.Check {
		return
	}
	if err := saveAppearance(g.dir, g.appearance); err != nil {
		g.controller.Notice("外观保存失败："+err.Error(), true)
	}
}
func (g *Game) reloadImage(img image.Image) {
	if g.wallpaper != nil {
		g.wallpaper.Dispose()
		g.wallpaper = nil
	}
	if img != nil {
		g.wallpaper = newWallpaperImage(img)
	}
	g.backgroundDirty, g.dirty = true, true
}
func (g *Game) removeWallpaper() {
	old := g.appearance.Wallpaper
	next := g.appearance
	next.Wallpaper, next.Name = "", ""
	if !g.options.Check {
		if err := saveAppearance(g.dir, next); err != nil {
			g.controller.Notice(err.Error(), true)
			return
		}
		if old != "" && filepath.Base(old) == old {
			os.Remove(filepath.Join(g.dir, "wallpapers", old))
		}
	}
	g.appearance = next
	g.reloadImage(nil)
}
