package rainui

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

// Genuine source playback, not paused-animation seek samples. This establishes
// which paint inputs stay invariant over a full alternate cycle and pause /
// resume. It is not a desktop DPI, frame-rate or process-memory acceptance.
func TestWaveRunningSourceKeepsPaintGeometry(t *testing.T) {
	data, err := os.ReadFile("testdata/hero-wave-running-source.json")
	if err != nil {
		t.Fatal(err)
	}
	var source struct {
		Cases []struct {
			Width         int
			DPR           float64
			CaptureSHA256 string
			Hashes        map[string]string
			Phases        []struct {
				Name       string
				FrameCount int
				PaintKeys  []json.RawMessage
				Waves      []struct {
					Animations []struct {
						Time  float64
						State string
						Rate  float64
					}
				}
			}
		}
	}
	if err = json.Unmarshal(data, &source); err != nil || len(source.Cases) != 4 {
		t.Fatal("incomplete original continuous playback evidence", err)
	}
	for _, c := range source.Cases {
		if c.DPR != 1 || len(c.CaptureSHA256) != 64 || len(c.Hashes) != 3 || len(c.Phases) != 5 {
			t.Fatal("missing original capture provenance or phases")
		}
		var running json.RawMessage
		var startTime, cycleTime float64
		for i, p := range c.Phases {
			if p.Name != []string{"idle", "running", "cycle", "paused", "resumed"}[i] || p.FrameCount < 2 || len(p.PaintKeys) != 1 || len(p.Waves) != 2 {
				t.Fatalf("width=%d incomplete phase %s", c.Width, p.Name)
			}
			for _, wave := range p.Waves {
				want := "running"
				if p.Name == "idle" || p.Name == "paused" {
					want = "paused"
				}
				if len(wave.Animations) != 1 || wave.Animations[0].State != want || wave.Animations[0].Rate != 1 {
					t.Fatalf("width=%d phase=%s source animation was not naturally %s", c.Width, p.Name, want)
				}
			}
			if p.Name == "running" {
				running = p.PaintKeys[0]
				startTime = p.Waves[0].Animations[0].Time
			}
			if i >= 2 && !bytes.Equal(running, p.PaintKeys[0]) {
				t.Fatalf("width=%d phase=%s changed source SVG paint geometry", c.Width, p.Name)
			}
			if p.Name == "cycle" {
				cycleTime = p.Waves[0].Animations[0].Time
			}
		}
		if startTime <= 0 || cycleTime-startTime < 15000 {
			t.Fatalf("width=%d source did not complete a natural alternate cycle", c.Width)
		}
	}
}
