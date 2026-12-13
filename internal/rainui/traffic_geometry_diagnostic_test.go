package rainui

import (
	"github.com/hajimehoshi/ebiten/v2/vector"
	"math"
	"os"
	"rain/internal/kernel"
	"reflect"
	"testing"
	"time"
)

func trafficDiagnosticOps(p *vector.Path) int {
	subs := reflect.ValueOf(p).Elem().FieldByName("subPaths")
	total := 0
	for i := 0; i < subs.Len(); i++ {
		total += subs.Index(i).FieldByName("ops").Len()
	}
	return total
}

func TestTrafficGeometryDiagnostic(t *testing.T) {
	if os.Getenv("RAIN_TRAFFIC_GEOMETRY_DIAGNOSTIC") != "1" {
		t.Skip("explicit geometry diagnostic")
	}
	now := time.Unix(1800000000, 0)
	for _, width := range []float64{240, 660} {
		for _, pattern := range []string{"flat", "spike", "small-noise", "alternate"} {
			for _, n := range []int{10, 30, 60} {
				points := make([]kernel.TrafficPoint, n)
				for i := range points {
					v := 0.0
					switch pattern {
					case "spike":
						if i == n/2 {
							v = 1 << 25
						}
					case "small-noise":
						v = 100 + math.Sin(float64(i))*0.001
					case "alternate":
						v = float64(i%2) * 100
					}
					points[i] = kernel.TrafficPoint{At: now.Add(time.Duration(i-n) * time.Second), Up: v, Down: v}
				}
				pts := sparkPoints(points, 0, width, 50)
				var path, stroke vector.Path
				path.MoveTo(float32(pts[0].x+4), float32(pts[0].y+4))
				for i := 1; i < len(pts); i++ {
					a, b := pts[i-1], pts[i]
					third := (b.x - a.x) / 3
					lo, hi := min(a.y, b.y), max(a.y, b.y)
					c1, c2 := clamp(a.y+a.slope*third, lo, hi), clamp(b.y-b.slope*third, lo, hi)
					path.CubicTo(float32(a.x+third+4), float32(c1+4), float32(b.x-third+4), float32(c2+4), float32(b.x+4), float32(b.y+4))
				}
				stroke.AddStroke(&path, &vector.AddStrokeOptions{StrokeOptions: vector.StrokeOptions{Width: 2, LineCap: vector.LineCapRound, LineJoin: vector.LineJoinRound}})
				t.Logf("width=%g pattern=%s n=%d pathOps=%d strokeOps=%d", width, pattern, n, trafficDiagnosticOps(&path), trafficDiagnosticOps(&stroke))
			}
		}
	}
}
