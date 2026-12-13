package rainui

import (
	"math"
	"testing"
)

func TestUsageRampAnchorsAndContinuousTangents(t *testing.T) {
	for i, want := range usageColorAnchors {
		if got := usageFromLab(usageRampLab(float64(i))); got != want {
			t.Fatalf("anchor %d: %v != %v", i, got, want)
		}
	}
	const step = .00001
	for _, level := range []float64{1, 2} {
		left, at, right := usageRampLab(level-step), usageRampLab(level), usageRampLab(level+step)
		for channel := range at {
			a, b := (at[channel]-left[channel])/step, (right[channel]-at[channel])/step
			if math.Abs(a-b) > .0001 {
				t.Fatalf("colour velocity jumps at %.0f GB: %v %v", level*20, a, b)
			}
		}
	}
	// Every sub-interval must change smoothly, not merely hit three anchors.
	before := usageToLab(usageFromLab(usageRampLab(0)))
	for i := 1; i < usagePaletteSize; i++ {
		level := float64(i) * 3 / (usagePaletteSize - 1)
		after := usageToLab(usageFromLab(usageRampLab(level)))
		delta := 0.0
		for c := range after {
			delta += (after[c] - before[c]) * (after[c] - before[c])
		}
		if math.Sqrt(delta) > .008 {
			t.Fatalf("visible ramp step near %.2f GB: %.5f", level*20, math.Sqrt(delta))
		}
		before = after
	}
}
