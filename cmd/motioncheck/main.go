// Command motioncheck renders only isolated subscription decorations for a
// deterministic comparison against the original WebGL renderer and CSS.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/rainui"
)

func main() {
	out := flag.String("out", "artifacts/subscription-motion", "comparison output")
	connection := flag.String("connection-source", "", "Render the connection orb against the source frames at this path")
	dpr := flag.Float64("dpr", 1, "Device scale for isolated connection/wave rendering (1 through 2)")
	hero := flag.Bool("hero", false, "Render only source SVG waves, without a controller or fonts")
	unorm := flag.Bool("unorm", false, "Compare GPU color stores and source-over blending in isolation")
	maskSource := flag.String("hero-mask-source", "", "Original DOM mask cases to render through the native wave shader")
	wallpaperSource := flag.String("wallpaper-source", "", "Original DOM wallpaper cases to render with the production cover/scrim path")
	appearance := flag.String("appearance-dir", "", "Independent reference appearance directory")
	storage := flag.Bool("storage", false, "Export deterministic whole production Draw frames for storage before/after parity")
	textSource := flag.String("text-source", "", "Original Canvas colored/phase glyph masks to compare on actual GPU")
	flag.Parse()
	absolute, err := filepath.Abs(*out)
	if err == nil {
		if *storage {
			err = rainui.CheckStorageFrames(absolute, *appearance)
		} else if *textSource != "" {
			err = rainui.CheckSourceText(*textSource, absolute)
		} else if *wallpaperSource != "" {
			err = rainui.CheckWallpaperSource(*wallpaperSource, *appearance, absolute)
		} else if *unorm {
			err = rainui.CheckColorStore(absolute)
		} else if *hero {
			err = rainui.CheckHeroMotion(absolute, *dpr, *maskSource)
		} else if *connection != "" {
			err = rainui.CheckConnectionMotion(*connection, absolute, *dpr)
		} else {
			err = rainui.CheckSubscriptionMotion(absolute)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
