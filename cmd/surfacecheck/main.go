// Command surfacecheck compares original DOM background-layer pixels with the
// production Go shader in an isolated hidden native Vulkan window.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"rain/internal/rainui"
)

func main() {
	input := flag.String("source", "", "new original DOM surface capture directory")
	out := flag.String("out", "", "new comparison output directory")
	flag.Parse()
	if *input == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "--source and --out are required")
		os.Exit(2)
	}
	source, err := filepath.Abs(*input)
	if err == nil {
		var output string
		output, err = filepath.Abs(*out)
		if err == nil {
			err = rainui.CheckSurfaceSource(source, output)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
