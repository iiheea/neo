package rainui

import "testing"

func TestConnectedNodeFillFollowsGlobalCardShade(t *testing.T) {
	for _, tc := range []struct {
		name         string
		shade, hover float64
		white, blue  float32
	}{
		{name: "shade zero", shade: 0, white: 0, blue: 0},
		{name: "half shade", shade: .5, white: .08, blue: .06},
		{name: "full shade", shade: 1, white: .16, blue: .12},
		{name: "hover follows global shade", shade: .5, hover: 1, white: .0928, blue: .0696},
		{name: "inputs clamp", shade: 2, hover: 2, white: .16, blue: .12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			white, blue := nodeInUseGradientAlpha(tc.shade, tc.hover)
			if white != tc.white || blue != tc.blue {
				t.Fatalf("node fill alpha at shade %.2f hover %.2f = (%.4f, %.4f), want (%.4f, %.4f)", tc.shade, tc.hover, white, blue, tc.white, tc.blue)
			}
		})
	}
}
