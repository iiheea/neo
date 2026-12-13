package rainui

// Port of thinking-orbs 0.3.2 frameGlobe/frameWeb, resolvePreset(...,20).
// MIT License, Copyright (c) 2026 Jakub Antalik. See licenses/ThinkingOrbs-*.
import (
	"github.com/hajimehoshi/ebiten/v2"
	"image/color"
	"math"
	"sort"
)

type operationDot struct{ X, Y, Z, R, White, A float64 }
type operationLine struct{ X1, Y1, X2, Y2, White, A, W float64 }

func webNodes(t float64) [8][3]float64 {
	var nodes [8][3]float64
	for i := range nodes {
		fi := float64(i)
		y := 1 - 2*(fi+.5)/8
		rad := math.Sqrt(1 - y*y)
		angle := fi * math.Pi * (3 - math.Sqrt(5))
		x, z := rad*math.Cos(angle), rad*math.Sin(angle)
		x += .6 * (noiseOrb(fi*.31+9, t*.24) - .5)
		y += .6 * (noiseOrb(fi*.53+27, t*.21) - .5)
		z += .6 * (noiseOrb(fi*.77+55, t*.27) - .5)
		l := math.Sqrt(x*x + y*y + z*z)
		nodes[i] = [3]float64{x / l, y / l, z / l}
	}
	return nodes
}
func operationLines(phase string, seconds float64) []operationLine {
	if phase != "downloading" {
		return nil
	}
	t := seconds * 6.63
	nodes := webNodes(t)
	pt := orbProjection(t*.12, .32, 8)
	var lines []operationLine
	for i := range nodes {
		for j := i + 1; j < len(nodes); j++ {
			a, b := nodes[i], nodes[j]
			dx, dy, dz := a[0]-b[0], a[1]-b[1], a[2]-b[2]
			d := math.Sqrt(dx*dx + dy*dy + dz*dz)
			if d >= .72 {
				continue
			}
			x1, y1, z1 := pt(a[0], a[1], a[2])
			x2, y2, z2 := pt(b[0], b[1], b[2])
			depth := ((z1+z2)/2 + 1) / 2
			lines = append(lines, operationLine{x1, y1, x2, y2, .42, (1 - d/.72) * (.3 + .55*depth), max(.6, .8*math.Pow(20.0/300, .6))})
		}
	}
	return lines
}

func orbProjection(yaw, tilt, scale float64) func(float64, float64, float64) (float64, float64, float64) {
	st, ct, sy, cy := math.Sin(tilt), math.Cos(tilt), math.Sin(yaw), math.Cos(yaw)
	return func(x, y, z float64) (float64, float64, float64) {
		x1, z1 := x*cy+z*sy, -x*sy+z*cy
		return 10 + x1*scale, 10 - (y*ct-z1*st)*scale, y*st + z1*ct
	}
}
func hashOrb(a, b float64) float64 {
	v := math.Sin(a*12.9898+b*78.233) * 43758.5453
	return v - math.Floor(v)
}
func noiseOrb(x, y float64) float64 {
	xi, yi := math.Floor(x), math.Floor(y)
	fx, fy := smooth(x-xi), smooth(y-yi)
	a, b, c, d := hashOrb(xi, yi), hashOrb(xi+1, yi), hashOrb(xi, yi+1), hashOrb(xi+1, yi+1)
	return a + (b-a)*fx + (c-a)*fy + (a-b-c+d)*fx*fy
}
func operationDots(phase string, seconds float64) []operationDot {
	dots := []operationDot{}
	rs := math.Pow(20.0/300, .6)
	if phase != "downloading" {
		t := seconds * 2.665
		project := orbProjection(t*.5, .4+.06*math.Sin(t*.35), 8.2)
		scan := t * (.5 + 1.2*4.335)
		// scaleCounts(.105) => 6 latitude rings, 14 longitude density;
		// scaleRadii(1.75) changes rBase/rDepth, NOT rBoost.
		for li := 0; li <= 6; li++ {
			lat := -math.Pi/2 + float64(li)/6*math.Pi
			co, si := math.Cos(lat), math.Sin(lat)
			count := max(1, int(math.Floor(math.Abs(co)*14+.5)))
			for lj := 0; lj < count; lj++ {
				lon := float64(lj) / float64(count) * 2 * math.Pi
				x, y, z := project(co*math.Cos(lon), si, co*math.Sin(lon))
				depth := (z + 1) / 2
				angle := lon + t*.5 - scan
				d := math.Atan2(math.Sin(angle), math.Cos(angle))
				boost := math.Exp(-d*d/.18) * max(0, z)
				dots = append(dots, operationDot{x, y, z, (.6*1.75 + 1.7*1.75*depth + boost) * rs, .62 - .54*depth, .45 + .55*min(1, boost)})
			}
		}
	} else {
		t := seconds * 6.63
		project := orbProjection(t*.12, .32, 8)
		const count = 8
		nodes := webNodes(t)
		for i, n := range nodes {
			x, y, z := project(n[0], n[1], n[2])
			depth := (z + 1) / 2
			pulse := 1 + .25*math.Sin(t*1.4+float64(i)*2.7)
			dots = append(dots, operationDot{x, y, z, (1.4*1.52 + 1.8*1.52*depth) * pulse * rs, .55 - .45*depth, 1})
		}
		seg := math.Floor(t * .55)
		a, b := int(math.Floor(hashOrb(seg, 1.7)*count)), int(math.Floor(hashOrb(seg, 4.2)*count))
		if a != b {
			f := t*.55 - math.Floor(t*.55)
			x, y, z := mix(nodes[a][0], nodes[b][0], f), mix(nodes[a][1], nodes[b][1], f), mix(nodes[a][2], nodes[b][2], f)
			l := max(1e-6, math.Sqrt(x*x+y*y+z*z))
			px, py, zr := project(x/l, y/l, z/l)
			depth := (zr + 1) / 2
			dots = append(dots, operationDot{px, py, zr, (1.4*1.52*1.5 + 1.8*1.52*depth) * rs, .05, .5 + .5*depth})
		}
	}
	for i := range dots {
		dots[i].R = max(.3, dots[i].R)
	}
	sort.SliceStable(dots, func(i, j int) bool { return dots[i].Z < dots[j].Z })
	return dots
}
func (g *Game) drawOperationOrb(dst *ebiten.Image, r rect, phase string) {
	for _, l := range operationLines(phase, g.clock) {
		ink := uint8(math.Round((1 - clamp(l.White, 0, 1)) * 255))
		g.line(dst, r.x+l.X1, r.y+l.Y1, r.x+l.X2, r.y+l.Y2, l.W, color.NRGBA{ink, ink, ink, uint8(clamp(l.A, 0, 1) * 255)})
	}
	for _, d := range operationDots(phase, g.clock) {
		ink := uint8(math.Round((1 - clamp(d.White, 0, 1)) * 255))
		g.circle(dst, r.x+d.X, r.y+d.Y, d.R, color.NRGBA{ink, ink, ink, uint8(clamp(d.A, 0, 1) * 255)})
	}
}
