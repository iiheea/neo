package rainui

import (
	"encoding/json"
	"os"
	"testing"
)

func TestWaveSourceTriangulation(t *testing.T) {
	input := os.Getenv("RAIN_WAVE_GPU_TRIANGLES")
	if input == "" {
		t.Skip("requires independent source triangulation fixtures")
	}
	data, err := os.ReadFile(input)
	if err != nil {
		t.Fatal(err)
	}
	var cases []waveGPUCase
	if err = json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if len(c.Triangles) == 0 {
			continue
		}
		points := make([]wavePoint, len(c.Inner))
		for i, p := range c.Inner {
			points[i] = wavePoint{p[0], p[1]}
		}
		got, err := waveSweepTriangles(points)
		if err != nil {
			t.Fatalf("%g/%g/%t/%s: %v", c.W, c.DPR, c.Front, c.Mode, err)
		}
		if len(got) != len(c.Triangles) {
			t.Fatalf("triangle count %d want %d", len(got), len(c.Triangles))
		}
		for i, tri := range got {
			for j, p := range tri {
				if p.x != c.Triangles[i][j][0] || p.y != c.Triangles[i][j][1] {
					t.Fatalf("%g/%g/%t/%s triangle %d corner %d differs", c.W, c.DPR, c.Front, c.Mode, i, j)
				}
			}
		}
	}
}
