package rainui

import "testing"

func TestRuntimeScenarioRequiresActualFrames(t *testing.T) {
	for _, scene := range []string{"overview", "subscriptions"} {
		t.Run(scene, func(t *testing.T) {
			valid := func() []runtimeSample {
				names := []string{"collapsed-start", "collapsed-end", "expanded-start", "expanded-end"}
				if scene == "overview" {
					names = []string{"overview-idle-start", "overview-idle-end", "overview-thinking-start", "overview-thinking-end"}
				}
				s := make([]runtimeSample, 4)
				for i := range s {
					s[i] = runtimeSample{Name: names[i], At: []float64{2, 6, 7, 11}[i], Frames: []int{120, 360, 420, 660}[i]}
				}
				s[3].HeroWaveBuilds, s[3].WaveCompositions = 240, 240
				s[3].HeroWaveClock, s[3].ConnectionWavesRunning = 4, true
				return s
			}
			checks, wave := runtimeScenarioChecks(scene, valid())
			if checks["passed"] != true || (wave != nil && wave["passed"] != true) {
				t.Fatalf("normal 240-frame sequence rejected: %v %v", checks, wave)
			}
			for _, name := range []string{"106-frames", "219-frames", "idle-frames", "missing", "order", "counter-reset", "long-sample", "wave-frozen"} {
				t.Run(name, func(t *testing.T) {
					s := valid()
					switch name {
					case "106-frames":
						s[3].Frames = s[2].Frames + 106
						s[3].HeroWaveBuilds, s[3].WaveCompositions = 106, 106
					case "219-frames":
						s[3].Frames = s[2].Frames + 219
						s[3].HeroWaveBuilds, s[3].WaveCompositions = 219, 219
					case "idle-frames":
						s[1].Frames = s[0].Frames + 132
					case "missing":
						s = s[:3]
					case "order":
						s[0].Name = "wrong-stage"
					case "counter-reset":
						s[3].Frames = 0
					case "long-sample":
						s[3].At = 15
					case "wave-frozen":
						if scene != "overview" {
							return
						}
						s[3].HeroWaveBuilds = 0
					}
					checks, _ := runtimeScenarioChecks(scene, s)
					if checks["passed"] != false {
						t.Fatalf("invalid measurement accepted: %v", checks)
					}
				})
			}
		})
	}
}
