//go:build windows && amd64

package vulkan

import (
	"bytes"
	"image"
	"os"
	"testing"

	"github.com/hajimehoshi/ebiten/v2/internal/graphicsdriver"
)

func TestIdleBatchesSkipSubmissionWithoutDelayingOwnersOrNextUpload(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("explicit native Vulkan opt-in required for GPU test")
	}
	g, err := NewGraphics()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Initialize(); err != nil {
		t.Fatal(err)
	}
	before := g.submissions.Load()
	emptyBefore := g.emptyBatches.Load()
	var released int
	for range 300 {
		if err = g.Begin(); err != nil {
			t.Fatal(err)
		}
		g.releases = append(g.releases, func() { released++ })
		if err = g.End(graphicsdriver.FlushModeEndFrame); err != nil {
			t.Fatal(err)
		}
	}
	if g.submissions.Load() != before || g.emptyBatches.Load()-emptyBefore != 300 {
		t.Fatal("idle updates submitted GPU work or did not finish CPU bookkeeping")
	}
	if released != 300 || len(g.releases) != 0 || g.recording || g.commandsRecorded {
		t.Fatal("idle frame delayed owner release or kept an unfinished command buffer")
	}
	for _, release := range g.releases[:cap(g.releases)] {
		if release != nil {
			t.Fatal("completed idle callback remains reachable")
		}
	}
	img, err := g.NewImage(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{23, 41, 59, 255, 0, 0, 0, 0}
	region := image.Rect(0, 0, 2, 1)
	if err = img.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: want, Region: region}}); err != nil {
		t.Fatal(err)
	}
	actual := make([]byte, len(want))
	if err = img.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: actual, Region: region}}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(actual, want) || g.submissions.Load() != before+1 {
		t.Fatal("first real transfer after idle was lost, changed or submitted more than once")
	}
	img.Dispose()
	if err = g.End(graphicsdriver.FlushModeEndFrame); err != nil {
		t.Fatal(err)
	}
	if img.(*Image).handle != 0 || len(g.releases) != 0 || g.submissions.Load() != before+1 {
		t.Fatal("disposing an idle image delayed native release or submitted empty work")
	}
	if err = g.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if !g.resourcesReleased.Load() {
		t.Fatal("idle shutdown retained driver resources")
	}
}

func TestTransfersRemainNonemptyWhenImageLayoutIsUnchanged(t *testing.T) {
	if os.Getenv("RAIN_VULKAN_SHADER_PACK") == "" {
		t.Skip("explicit native Vulkan opt-in required for GPU test")
	}
	g, err := NewGraphics()
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if err = g.Initialize(); err != nil {
		t.Fatal(err)
	}
	img, err := g.NewImage(2, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer img.Dispose()
	region := image.Rect(0, 0, 2, 1)
	want := make([]byte, 8)
	for n := range 3 {
		copy(want, []byte{byte(31 + n), 61, 93, 255, 13, 29, 43, 255})
		before := g.submissions.Load()
		if err = img.WritePixels([]graphicsdriver.PixelsArgs{{Pixels: want, Region: region}}); err != nil {
			t.Fatal(err)
		}
		if err = g.End(graphicsdriver.FlushModeEndFrame); err != nil {
			t.Fatal(err)
		}
		if g.submissions.Load() != before+1 {
			t.Fatalf("upload %d with unchanged image layout was treated as empty", n)
		}
	}
	for n := range 3 {
		before := g.submissions.Load()
		actual := make([]byte, len(want))
		if err = img.ReadPixels([]graphicsdriver.PixelsArgs{{Pixels: actual, Region: region}}); err != nil {
			t.Fatal(err)
		}
		if g.submissions.Load() != before+1 || !bytes.Equal(actual, want) {
			t.Fatalf("readback %d with unchanged image layout was skipped or changed: %v", n, actual)
		}
	}
}
