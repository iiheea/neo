package rainui

import "math"

func cssFloor(value float64) float64 { return math.Floor(value*64) / 64 }

// Blink ExpandFlexibleTracks works in raw 1/64px units. Both each flex
// multiplication and its carried remainder are float32; distributing in
// pixel-space float64 leaves different remainders even before rasterization.
func cssFlexTracks(width float64, factors ...float32) []float64 {
	sum := float32(0)
	for _, factor := range factors {
		sum += factor
	}
	unit := float32(cssFloor(width)*64) / max(1, sum)
	leftover := float32(0)
	tracks := make([]float64, len(factors))
	for i, factor := range factors {
		share := unit*factor + leftover
		raw := int64(share + float32(1.1920928955078125e-7))
		tracks[i] = float64(raw) / 64
		leftover = max(share-float32(raw), 0)
	}
	return tracks
}

// Equal CSS grid tracks accumulate a single resolved unit. Rounding every
// card's width independently drops the remainder again in each column.
func equalGridTrack(width, gap float64, columns, index int) (left, size float64) {
	unit := float64(float32((width - float64(columns-1)*gap) / float64(columns)))
	start := cssFloor(unit * float64(index))
	return start + float64(index)*gap, cssFloor(unit*float64(index+1)) - start
}

// These are the production liquid-glass.css / liquid-native.css grid rules,
// expressed in logical pixels. View width (not the remaining content width)
// determines the existing 1160px breakpoint.
type dashboardLayout struct {
	hero              rect
	speed             [2]rect
	mode              rect
	toggle            [2]rect
	info              [4]rect
	telemetry, groups rect
	height            float64
}

func dashboardGrid(area rect, windowWidth, heroHeight, infoHeight float64) dashboardLayout {
	const gap = 12.0
	infoHeight = max(144, infoHeight)
	d := dashboardLayout{}
	y := area.y
	narrow := windowWidth <= 1160
	if narrow {
		d.hero = rect{area.x, y, area.w, heroHeight}
		y += heroHeight + gap
		w := (area.w - gap) / 2
		for i := range 2 {
			d.speed[i] = rect{area.x + float64(i)*(w+gap), y, w, 146.25}
		}
		y += 146.25 + gap
		d.mode = rect{area.x, y, area.w, 40}
		y += 52
		for i := range 2 {
			d.toggle[i] = rect{area.x + float64(i)*(w+gap), y, w, 24}
		}
		y += 36
		for i := range 4 {
			h := infoHeight
			first := infoHeight
			if infoHeight <= 144 {
				first = 106
				h = 106
				if i >= 2 {
					h = 138
				}
			}
			d.info[i] = rect{area.x + float64(i%2)*(w+gap), y + float64(i/2)*(first+gap), w, h}
		}
		y = d.info[3].y + d.info[3].h + gap
		d.telemetry = rect{area.x, y, area.w, 250}
		y += 262
		d.groups = rect{area.x, y, area.w, 60}
		y += 72
	} else {
		w := (area.w - gap*2) / 4
		d.hero = rect{area.x, y, w * 2, heroHeight}
		for i := range 2 {
			d.speed[i] = rect{area.x + w*2 + gap + float64(i)*(w+gap), y, w, heroHeight}
		}
		y += heroHeight + gap
		d.mode = rect{area.x, y, w * 2, 52}
		for i := range 2 {
			d.toggle[i] = rect{d.speed[i].x, y, w, 52}
		}
		y += 64
		w = (area.w - gap*3) / 4
		for i := range 4 {
			d.info[i] = rect{area.x + float64(i)*(w+gap), y, w, infoHeight}
		}
		y += infoHeight + gap
		// Blink's CSS grid tracks use 1/64px layout units, including the
		// separately resolved final track, not an unsnapped remainder.
		w = cssFloor((area.w - gap) * .6)
		h := max(250, area.y+area.h-y)
		d.telemetry = rect{area.x, y, w, h}
		d.groups = rect{area.x + w + gap, y, cssFloor((area.w - gap) * .4), h}
		y += h + gap
	}
	d.height = y - area.y - gap
	return d
}

type subscriptionLayout struct{ usage, schedule, list, records rect }

func subscriptionGrid(area rect, windowWidth float64) subscriptionLayout {
	y := area.y + 39
	if windowWidth <= 1160 {
		// The original profiles page reserves its native vertical scrollbar
		// (15px) and 2px right padding before sizing its child cards.
		area.w -= 17
		return subscriptionLayout{rect{area.x, y, area.w, 130}, rect{area.x, y + 141, area.w, 40}, rect{area.x, y + 192, area.w, 0}, rect{area.x, y + 192, area.w, 240}}
	}
	// CSS minmax(0,1.35fr) minmax(300px,.9fr), gap:11px.
	unit := float64(float32((area.w - 11) / 2.25))
	w := cssFloor(min(unit*1.35, area.w-11-300))
	right := max(300, cssFloor(unit*2.25)-w)
	return subscriptionLayout{rect{area.x, y, w, 130}, rect{area.x, y + 141, w, 40}, rect{area.x, y + 192, w, 0}, rect{area.x + w + 11, y, right, area.h - 39}}
}
