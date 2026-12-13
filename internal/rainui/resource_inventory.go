package rainui

import (
	"fmt"
	"sort"

	"github.com/hajimehoshi/ebiten/v2"
)

// Diagnostic snapshots count owned image roots, never their cropped aliases.
// RGBA payloads and the engine's atlas estimate are separate: neither is RAM,
// and driver allocations, glyph atlases and framebuffer overhead may differ.
type imageAllocation struct {
	Name   string `json:"name"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Bytes  int64  `json:"rgba_bytes"`
}

type imageInventory struct {
	OwnedBytes int64             `json:"owned_rgba_bytes"`
	Count      int               `json:"owned_image_count"`
	Groups     map[string]int64  `json:"group_rgba_bytes"`
	Images     []imageAllocation `json:"images"`
}

// imageInventorySummary keeps aggregate ownership measurements without
// allocating and sorting one formatted record per live image. Runtime samples
// use this form so diagnostics do not inflate the heap they are measuring.
type imageInventorySummary struct {
	OwnedBytes int64            `json:"owned_rgba_bytes"`
	Count      int              `json:"owned_image_count"`
	Groups     map[string]int64 `json:"group_rgba_bytes"`
}

func (g *Game) imageInventory() imageInventory {
	return g.collectImageInventory(true)
}

func (g *Game) imageInventorySummary() imageInventorySummary {
	result := g.collectImageInventory(false)
	return imageInventorySummary{OwnedBytes: result.OwnedBytes, Count: result.Count, Groups: result.Groups}
}

func (g *Game) collectImageInventory(includeImages bool) imageInventory {
	result := imageInventory{Groups: map[string]int64{}}
	seen := map[*ebiten.Image]bool{}
	add := func(group, name string, img *ebiten.Image) {
		if img == nil || seen[img] {
			return
		}
		seen[img] = true
		n := imageBytes(img)
		result.OwnedBytes += n
		result.Groups[group] += n
		result.Count++
		if includeImages {
			b := img.Bounds()
			result.Images = append(result.Images, imageAllocation{group + "/" + name, b.Dx(), b.Dy(), n})
		}
	}
	for name, img := range map[string]*ebiten.Image{
		"base": g.base, "backdrop": g.backdrop, "glass-backdrop": g.glassBackdrop,
		"card-backdrop": g.cardBackdrop, "material": g.material,
	} {
		add("surfaces", name, img)
	}
	for name, img := range map[string]*ebiten.Image{
		"wallpaper": g.wallpaper, "mark": g.mark, "usage-ramp": g.usagePalette,
	} {
		add("assets", name, img)
	}
	for name, img := range g.icons {
		if includeImages {
			add("assets", name, img)
		} else {
			add("assets", "", img)
		}
	}
	for name, shadow := range g.shadowAssets {
		for i, img := range shadow.tiles {
			if includeImages {
				add("assets", fmt.Sprintf("%s/tile-%d", name, i), img)
			} else {
				add("assets", "", img)
			}
		}
	}
	for name, img := range map[string]*ebiten.Image{
		"page-entry": g.transitionImage, "modal": g.modalLayer, "modal-foreground": g.modalForeground,
		"modal-backdrop": g.modalBackdrop, "scrim-backdrop": g.scrimBackdrop, "scrim-stage": g.scrimStage,
		"wallpaper": g.wallpaperLayer, "choice": g.choiceLayer, "node-sheet": g.nodeSheetContent,
		"wallpaper-button": g.chromeWallpaperLayer,
		"backup-disabled":  g.backupDisabledLayer, "inspector": g.inspectorLayer, "inspector-previous": g.inspectorGhost,
		"subscription-press": g.subscriptionPressLayer,
	} {
		add("temporary", name, img)
	}
	for name, img := range map[string]*ebiten.Image{
		"blur-a": g.blurScratchA, "blur-b": g.blurScratchB,
		"lens-a": g.lensScratchA, "lens-b": g.lensScratchB,
		"switch-backdrop": g.switchBackdrop,
		"curve-fill":      g.trafficFill, "curve-line": g.trafficLine,
	} {
		add("scratch", name, img)
	}
	add("overview", "hero", g.heroContent)
	add("overview", "orb", g.orbCanvas)
	if native := g.heroNative; native != nil {
		add("overview", "wave-mask", native.mask)
		add("overview", "wave-composed", native.composed)
		add("overview", "wave-output", native.output)
		for i, layer := range native.cache.layers {
			if layer != nil {
				for j, tile := range layer.tiles {
					add("overview", fmt.Sprintf("wave-%d/tile-%d", i, j), tile.image)
				}
			}
		}
	}
	for i, img := range g.overview.layers {
		add("overview", fmt.Sprint("data-", i), img)
	}
	for i, plot := range g.trafficPlots {
		add("overview", fmt.Sprint("curve-", i), plot.image)
	}
	for id, scene := range g.scenes {
		if includeImages {
			add("subscriptions", id+"/summary", scene.information)
			add("subscriptions", id+"/actions", scene.actionsLayer)
			add("subscriptions", id+"/amount", scene.amountLayer)
		} else {
			add("subscriptions", "", scene.information)
			add("subscriptions", "", scene.actionsLayer)
			add("subscriptions", "", scene.amountLayer)
		}
		for i, img := range scene.fieldLayers {
			if includeImages {
				add("subscriptions", fmt.Sprintf("%s/field-%d", id, i), img)
			} else {
				add("subscriptions", "", img)
			}
		}
	}
	for key, buffer := range g.metalBufferCache {
		for name, img := range map[string]*ebiten.Image{
			"mask": buffer.mask, "inner": buffer.inner, "glow-inner": buffer.glowInner,
			"ring": buffer.ring, "glow": buffer.glow, "glow-scratch": buffer.glowScratch,
		} {
			if includeImages {
				add("metal", fmt.Sprintf("%v/%s", key, name), img)
			} else {
				add("metal", "", img)
			}
		}
		for i, img := range buffer.reflectionOwners {
			if includeImages {
				add("metal", fmt.Sprintf("%v/reflection-%d", key, i), img)
			} else {
				add("metal", "", img)
			}
		}
	}
	for key, sprite := range g.metalSprites {
		if includeImages {
			add("metal-sprites", fmt.Sprint(key), sprite.image)
		} else {
			add("metal-sprites", "", sprite.image)
		}
	}
	for key, img := range g.masks {
		if includeImages {
			add("text-masks", fmt.Sprint(key), img)
		} else {
			add("text-masks", "", img)
		}
	}
	for key, shadow := range g.textShadows {
		if includeImages {
			add("text-shadows", fmt.Sprint(key), shadow.image)
		} else {
			add("text-shadows", "", shadow.image)
		}
	}
	for key, glyph := range g.sourceGlyphs {
		if includeImages {
			add("source-glyphs", fmt.Sprint(key), glyph.image)
		} else {
			add("source-glyphs", "", glyph.image)
		}
	}
	if includeImages {
		sort.Slice(result.Images, func(i, j int) bool { return result.Images[i].Name < result.Images[j].Name })
	}
	return result
}
