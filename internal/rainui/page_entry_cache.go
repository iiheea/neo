package rainui

// Nodes and logs have no separately painted moving content. During their
// original 280ms entry transform, keep the existing transition image and its
// untransformed hit/optics geometry. Real data/input/size changes still set
// dirty and redraw it. Animated pages continue through the original path.
func (g *Game) staticPageEntry() bool {
	return g.pageElapsed < .28 && (g.page == 1 || g.page == 3)
}

func (g *Game) invalidatePageEntryMotion() {
	// The overview still repaints its animated layers. Keep navigation motion
	// separate from a real data/layout invalidation during that repaint.
	if g.staticPageEntry() || (g.page == 0 && g.pageElapsed < .28) {
		g.entryChromeDirty = true
		g.pointerDirty = true
	} else {
		g.dirty = true
	}
}
