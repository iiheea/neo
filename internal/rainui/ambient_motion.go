package rainui

import "github.com/hajimehoshi/ebiten/v2"

// User-approved slower liquid metal motion, evaluated continuously.
const ambientMotionSpeed = .6

func (g *Game) prepareSubscriptionMaterial() {
	if !g.visibleSubscriptionCards() {
		return
	}
	g.drawSharedMaterial()
	// Read this frame's 96x96 material before queuing the header, card
	// masks and text. ReadPixels would otherwise stall on all those draws.
	g.updateMaterialSamples()
}

func (g *Game) drawSharedMaterial() {
	g.material.Clear()
	g.material.DrawRectShader(96, 96, g.metalShader, &ebiten.DrawRectShaderOptions{Uniforms: map[string]any{
		"Size": []float32{96, 96}, "Time": float32(g.decorativeTime() * ambientMotionSpeed), "Opacity": float32(1),
		"Repetition": float32(2), "Softness": float32(.09), "Shift": float32(.75),
		"ColorTint": []float32{136.0 / 255, 204.0 / 255, 1, 46.0 / 255},
	}})
	g.metalMaterialBuilds++
}

func (s *subScene) rainUniforms(width, height, scale, shade float64) map[string]any {
	if s.rainParameters == nil {
		s.rainParameters = map[string]any{"Size": make([]float32, 2)}
	}
	u := s.rainParameters
	size := u["Size"].([]float32)
	size[0], size[1] = float32(width*scale), float32(height*scale)
	u["Scale"], u["Progress"] = float32(scale), float32(s.value)
	u["RainTime"], u["GlassAlpha"] = float32(s.rainTime), float32(shade)
	return u
}

func (g *Game) drawSubscriptionRain(dst *ebiten.Image, scene *subScene, inner rect) {
	if scene.value == 0 && g.themeShade() == 0 {
		return
	}
	u := scene.rainUniforms(inner.w, inner.h, g.scale, g.themeShade())
	g.quad(dst, inner, g.subscriptionRainShader, [4]*ebiten.Image{}, u)
	g.subscriptionRainBuilds++
}
