module rain

go 1.26.0

toolchain go1.26.11

// Preserve CSS fractional font sizes in the native text shaper.
replace github.com/go-text/typesetting => ./third_party/typesetting

// Rain native Vulkan integration and retained engine allocation/lifecycle fixes.
replace github.com/hajimehoshi/ebiten/v2 => ./third_party/ebiten

require (
	github.com/go-ole/go-ole v1.3.0
	github.com/hajimehoshi/ebiten/v2 v2.10.6
	golang.org/x/image v0.45.0
	golang.org/x/sys v0.47.0
)

require (
	github.com/ebitengine/gomobile v0.0.0-20260820040257-d11f821a26a6 // indirect
	github.com/ebitengine/hideconsole v1.0.0 // indirect
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/srwiley/rasterx v0.0.0-20220730225603-2ab79fcdd4ef // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	gopkg.in/yaml.v3 v3.0.1
)
