# Rain local Ebitengine integration

## Empty correction triangles (2026-12-13)

For long paths, skip a quadratic correction only when two of its three
points coincide exactly. Advance the current point, preserve the winding
fan and apply the original sampling rules to every nonempty correction.
`duplicate-parity-v52` compares 512 native GPU images with the frozen v51
renderer. `duplicate-v52` contains the paired before/after measurements.

## Repeated fan endpoints (2026-12-13)

For paths of at least 64 operations, omit a fan triangle only if two
adjacent vertices have exactly equal destination coordinates after the
sample offset. The preceding vertex is local to each subpath. Keep the
separate Bezier correction pass and every original coverage sample.
`duplicate-parity-v51` compares the frozen renderer with this change on
512 nonempty native GPU images; `duplicate-v51` records both run orders.

## Desktop input for Rain (2026-12-13)

Rain opts out of native gamepad polling before the window loop. This skips
DirectInput controller enumeration on unrelated network device notifications.
The default remains enabled. Cursor sampling, keyboard, mouse, window and
display events still run on their original paths.

## First shared presentation (2026-12-13)

When an HWND is already bound, initialize the DirectComposition presenter
on the graphics thread before the first animated frame. Late-bound windows
still create it on demand. Shared texture sizing, submission and teardown
stay on their existing paths. The layered fallback does not use this object.

## Shared numeric vector scratch (2026-12-06)

fillPaths already serializes all work with theFillPathM. DrawTrianglesShader32
copies its input into image/command-queue storage before returning. The numeric
vertex/index scratch is therefore shared under that same lock, instead of being
retained separately by each pooled destination state. No path operations, AA
samples, fill rules, shader bytes, texture allocation/sampling, geometry or draw
order changes. The shared scratch retains its largest working capacity.

48 exact GPU outputs exercise twelve interleaved pending destinations, callback
and style changes, subimages, both fill rules, AA and four DPRs. 80 whole-page
outputs are byte-identical; module/engine checks and hidden lifecycle pass.
Two subscription pairs show lower resident, commit and cumulative allocation;
CPU is mixed, and the single overview pair has resident/allocation regressions.
Parent VERIFICATION.md preserves all counterexamples and timing limitations.

## Immutable descriptors with dynamic uniform offsets (2026-12-06)

Binding 0 uses a dynamic uniform-buffer descriptor. Every draw still uploads
its original bytes, using the actual per-draw offset; uint64 offsets too large
for Vulkan's uint32 dynamic argument stay in the immutable descriptor base.
A fixed 64-entry numeric handle table reuses sets only within one recording.
Keys include layout, buffer, base offset, range and all four source views.
Collisions allocate new sets and never rewrite sets referenced by recorded
commands. A new recording and Close clear the table. Buffer growth, transfers,
readback, fences, image/shader deferred destruction and all shader bytes remain.

1536 draws with independent expected pixels exercise varying uniforms, 96
textures, two layouts, arena growth, readback and destruction; sets 1536->427.
The existing pool-growth test explicitly forces misses to preserve that stress.
80 whole-page frames are byte-identical. Six isolated paired runs show repeatable
subscription resident/commit reductions, mixed phase CPU and slightly increased
cumulative allocations. Parent VERIFICATION.md retains these counterexamples;
descriptor counters are not claims of proportional RAM/CPU or compositor FPS.

## Unchanged graphics-state elision (2026-12-06)

The Windows Vulkan primary command buffer tracks scalar pipeline and buffer
bindings plus dynamic viewport/scissor values. It only omits identical state
commands; every new recording invalidates this state. All pipelines use dynamic
viewport/scissor, and no other path records graphics bindings on this command
buffer. Render passes, barriers, descriptor writes, indexed draws, transfers,
fence waits, presentation and deferred resource release remain unchanged. The
state contains no resource owners, pointers, image cache or visual quality knob.

A 600-draw GPU control with unconditional state and an independent RGBA reference
covers mixed targets, pipelines, source uploads, readback fences and buffer reuse;
3000 state calls become 941 with exact pixels. Existing buffer-growth tests,
80 whole-page RGBA cases and hidden lifecycle checks pass. Eight paired process
runs show lower committed memory but mixed resident memory and total CPU; the
parent VERIFICATION.md records every counterexample and scope limit. State-call
savings are not advertised as proportional CPU/RAM savings or full UI parity.

## Direct initialization of new unmanaged pixels (2026-12-06)

The Rain-local `NewUnmanagedImageFromPixels` constructor lets a synchronous
lossless decoder fill the ordinary `graphics.ManagedBytes` upload allocation.
It removes the separate full CPU RGBA image and subsequent pixel copy without
adding a pool or long-lived cache. It accepts only valid complete new unmanaged
image bounds, preserves nonzero origins, releases untransferred storage on error
or panic, and queues the original upload only after decoding has succeeded.
The callback must fill every premultiplied RGBA byte, cannot retain the slice,
and cannot invoke rendering APIs. Existing constructors and WritePixels remain
unchanged. UI/mipmap/buffered/atlas only pass ownership for this new-image path;
atlas validates the unmanaged type, complete length and unallocated backend.
Pre-frame calls retain the owner in the ordinary deferred queue until upload.

Root API and decoder error checks, 64 actual hidden Vulkan pixel/sample checks,
80 exact whole-page RGBA comparisons and hidden navigation/presentation/release
checks pass. Paired process tests reduce settled resident memory and cumulative
allocations, with mixed CPU and some earlier resident-memory counterexamples.
The parent VERIFICATION.md retains all measurements and acceptance limits;
this does not establish full original UI parity, compositor FPS or minimum RAM.

## Single-pointer native arguments (2026-12-06)

Six synchronous Vulkan call sites use `Device.invokePointer` to copy scalar
handles, offsets and counts into the existing argument buffer without interface
boxing. The actual `unsafe.Pointer` is retained in a GC-visible device field
through the call, followed by `runtime.KeepAlive`; a deferred clear releases the
reference on return. This path requires serialized calls, as does the existing
device-owned argument buffer. Calls with two pointers keep the original path.
Argument positions are checked and shader, image and command order are unchanged.

Read-only Win32 tests cover real pointer outputs at two positions, cleared
ownership, zero warmed allocations and invalid slots. Full pixels, hidden Vulkan
presentation/release and actual paired process measurements are recorded in the
root VERIFICATION.md. The small resident-memory improvement after repeated page
visits is not a claim that every process-memory sample or GPU usage decreases.

## Exact common float uniform encoding (2026-12-06)

Encode the public API's exact `float32` and `[]float32` types without repeated
reflection. Preserve the original float32/float64/float32 conversion, component
count errors, parameter order, absent zeros and ignored unknown names. Named
aliases, arrays, booleans and other numeric kinds keep the original generic path.
The returned numeric buffer still owns a synchronous copy; no cache or parameter
owner is added. All original shader sources and SPIR-V remain unchanged.

`internal/ui/rain_uniform_test.go` checks 5000 randomized scalar/vector cases,
signed zero, infinities, signaling/quiet NaN payloads, generic fallback and error
cases, caller-buffer mutation and zero warmed allocations. An independent old
source overlay is retained for the same encoding benchmark. Full before/after
pixels, hidden presentation and paired process results are in the root
VERIFICATION.md. Application-level reusable parameter maps were separately
withdrawn after their actual resident-memory results failed to improve.

## Atlas and command-buffer retention (2026-12-06)

Cap Rain's local atlas pages at 512 pixels while preserving the device's maximum
standalone image size. Larger images retain their original pixels in standalone
textures. This limits large sparse atlas backings; it neither downsamples nor
changes image coordinates, filters or the animation clock. Debug allocation
inventory separates atlas bounds/area estimates from actual process memory.

After a draw merges into its predecessor, reuse only its newest discarded
uniform allocation. The predecessor still owns its original parameter slice,
including when buffer growth moved the discarded copy into a new array. Tests
exercise the real merge path and distinct later parameter owners. Capacity above
the observed 120-completed-frame demand can be dropped after all commands and
finalizers have completed; intermediate flush peaks are included without ending
the observation window early. Small savings below 256 KiB are left alone.

## Vulkan uniform reflection without compiler graphs (2026-12-06)

Rain product shaders explicitly use `NewVulkanShader`, which validates the exact
registered Kage source and keeps the original legacy/pixel-unit compilation path.
`Program.UniformReflection` retains uniform names/types, texture metadata, source
identity and the exact unused-uniform filter, while releasing function bodies
and expression graphs. The original SPIR-V, shader source, uniform values and
GPU pipeline creation are unchanged. The original full program remains intact
for source compilers and independent diagnostics.

Only a driver explicitly implementing `SupportsShaderUniformReflection` may
create these shaders. Other backends return an error before entering a source
compiler. Vulkan can recreate resources from the retained reflection and the
registered pack. Regression checks cover filter equality for 1000 independent
parameter sets, preservation of the original graph, rejection by unsupported
drivers, exact whole-page pixels and hidden GPU presentation/release. Full
paired process results, including mixed CPU outcomes, are in VERIFICATION.md;
reflection-size or buffer-capacity savings alone are not total RAM claims.

## Shared submit, idle batches and accurate byte cache (2026-12-06)

On the Windows Vulkan shared-texture presentation path, append the shared image
copy and keyed-mutex handoff to the screen-render command buffer, then submit
and wait once. CPU readback, intermediate flushes, and the layered fallback
keep their existing paths. Native pixel tests compare the complete transferred
RGBA bytes, cover three sizes and repeated presentation without a new draw, and
assert one Vulkan batch for each completed shared copy.

Track whether the current command buffer contains actual Vulkan commands.
Begin/End and command-buffer reset still run for an idle update, as do descriptor
bookkeeping, owner release callbacks and upload-cursor reset. Skip only queue
submission, fence wait and fence reset when there was no GPU command. Real
transfers and shared presentation remain nonempty even when an image's logical
layout is unchanged. GPU tests exercise 300 idle updates, prompt release, later
upload/readback and repeated unchanged-frame presentation.

The byte pool now accounts for backing-array capacity rather than the length of
a short slice. Keep the original maximum count, byte budget and FIFO behavior;
compact after eviction and clear unused slots so obsolete byte arrays become
collectible. Pool tests cover reuse, capacity accounting, eviction, cleared
owners and concurrent explicit release. The exact-pixel and paired process
evidence is recorded in the parent `VERIFICATION.md`. This batch shows fewer
Vulkan submissions, but does not establish a consistent reduction in total
resident memory or CPU time.

## Scalar-only native arguments (2026-12-06)

`Device.invokeValues` copies only Vulkan handles, integer offsets and counts into
the existing device-owned call buffer. `vkCmdBindPipeline`,
`vkCmdBindIndexBuffer`, `vkCmdDrawIndexed` and `vkCmdEndRenderPass` use this path
to avoid boxing nonconstant numeric arguments. It must never receive converted
Go pointers. Pointer-bearing calls use `invoke` or the typed `invokePointer`
entry described above; command order, descriptors, shaders and image bytes
remain unchanged.

The added `scalar_windows_amd64_test.go` checks a primed read-only Win32 call for
zero allocations and compares both argument paths. Full native GPU tests remain
the coverage for the actual draw commands. A microbenchmark alone does not prove
lower total CPU or resident memory; see the paired process reports in the parent
VERIFICATION.md. The experimental UI recyclable-clip change was withdrawn.

## Reused native Vulkan upload storage (2026-12-06)

Device calls reuse one numeric argument buffer on the owning render thread;
the isolated device helpers retain their existing serialization. Pointer
arguments remain live through each native call. Vertex/index and uniform data
use distinct aligned ranges in persistently mapped coherent buffers. Growth
retires old storage after its GPU fence, and completed batches reset cursors.
Draws reusing vertices after a synchronous readback reserve those live ranges
again before another upload. No still-recorded draw is overwritten.

Uniform storage and descriptor pools grow from actual demand instead of fixed
4 MiB/32768-set reservations. Pools reset only after completion and are reused;
there is no draw-count cap or truncation. Shutdown unmaps and releases all arenas
and pools. Pixel uploads copy regions straight into coherent native staging,
without concatenating a second full image in Go memory; readbacks also avoid a
full zero-filled Go staging copy. Native copy descriptors reuse scratch storage.
Completed release closures are cleared so their old owners can be collected.

GPU tests cover 1536 different vertex/uniform ranges, descriptor growth/reuse,
mid-queue fence splitting, multi-region transfers, and owner/exit release.
The parent VERIFICATION.md records pixel equivalence and paired process results.
These changes preserve image formats, filtering, shader bytes, and animation
timing; they do not constitute full original UI or visible-frame acceptance.

## Current Windows amd64 native Vulkan path (2026-12-06)

Rain now explicitly selects native Vulkan. The historical OpenGL texture patch
below remains retained but is not the current Rain renderer or a fallback.
All 451 retained upstream files keep their original upstream hashes;
RAIN-UPSTREAM.json records updated retained hashes and every Rain-local source.
Run `python scripts/check-ebiten-manifest.py` from the parent project to verify.

Additional retained upstream edits are `graphics.go` (explicit backend enum),
`internal/ui/graphics.go` and `ui_glfw.go` (driver selection, transparent frame
submission and optional orderly shutdown), `internal/graphicscommand/thread.go`
(render-thread shutdown), and four GLFW files (`const.go`, `internal.go`,
`win32_window_windows.go`, `window.go`) for the native Windows transparency path.
Existing platform backends remain present; Rain does not silently select them.

Rain-local `internal/graphicsdriver/vulkan` implements device/queue ownership,
images, uploads/diagnostic readbacks, indexed drawing, blending, sampling,
SPIR-V shaders and shared GPU texture export. `directx/vulkan_presenter_*`
transports those same GPU pixels using a keyed mutex and a premultiplied
DirectComposition swap chain; it does not render the Rain interface. No CPU
image readback or layered-window upload occurs on that presentation path.
The original Rain 96x96 metal-color sampler remains and is counted separately.

Rain-local `cmd/kagespirv`, `internal/shaderir/spirv`,
`internal/ui/ui_vulkan_windows_amd64.go` and `vulkan_windows_amd64.go` supply
build-time shader compilation, uniform layouts and explicit registration.
The Rain shader pack embeds 47 shaders/94 SPIR-V stages. Missing assets fail
explicitly. The package JSON describes shader compilation only, not UI acceptance.

Explicit `SetVulkanHiddenPresentationForTesting` allows real submission only
when the test window started hidden and remains hidden. Ordinary hidden tests
still skip presentation. Tests never display or activate HWNDs. Shutdown drains
queued work on the owning render thread before GLFW teardown, waits for GPU,
releases every driver owner and propagates errors. Local tests cover Windows
ABI, clipped source-over transfer, shared texture bytes, three resizes, repeated
close and queued shutdown dispatch. Vulkan test opt-ins remain explicit.

Actual Rain ten-stage hidden submission passed, with zero presentation CPU
readbacks and verified exit release. This does not prove desktop composition,
full original pixel/interaction parity, visible FPS or low resource use.
The parent VERIFICATION.md records the remaining failures without tolerance.

## Failed shader creation and source identity (2026-12-06)

One further retained runtime file, `internal/graphicscommand/shader.go`, stores
the original creation error. `command.go` returns that error before touching a
missing shader GPU owner when a later queue is drained during shutdown. The
Rain-local `rain_shader_failure_test.go` reproduces this failure without GPU.

The Vulkan shader registration API additionally offers a no-window raw Kage
SHA256 check, used by Rain before constructing the game. It compares source
bytes with the build manifest rather than confusing raw source with the
engine's appended/converted fragment-source ID. Normal drawing is unchanged.
Regenerating the manifest after pinning project embedded-text line endings
left all 94 compiled SPIR-V stages byte-identical. The parent project now pins
its own embedded text while continuing to preserve every retained dependency
file's byte format. Current totals are 16 modified retained files and 24 local
sources/tests, all individually hashed in RAIN-UPSTREAM.json.

## Historical Windows OpenGL compact texture storage

Source: github.com/hajimehoshi/ebiten/v2 v2.10.6, module checksum
`h1:GXnY8UMglSjsszZJpBxbqzdQHkmWqS0vMxD/h93sE7k=`.
The upstream LICENSE and runtime library sources are retained. Examples,
development commands, misc tooling, skills, upstream tests and testdata are
omitted. RAIN-UPSTREAM.json records every retained file's upstream and local
SHA256. The original seven runtime patches are described below; current Vulkan
integration changes and Rain-local tools are additionally recorded above.

After successful Windows OpenGL initialization, before atlas.BeginFrame allocates
images, enable compact physical texture storage with the original 16px minimum.
Other operating systems and graphics backends keep upstream storage. The policy
is immutable throughout a running graphics context; atomic reads avoid races
between command construction and the render thread. This is a historical backend;
current Rain explicitly uses Vulkan.

- internal/graphics/math.go: add separate TextureImageSize and the one-way policy.
  InternalImageSize remains unchanged, including its original power-of-two result.
- internal/graphicscommand/image.go: report/cache actual physical texture sizes.
- internal/graphicsdriver/opengl/graphics.go: allocate those physical dimensions;
  enable the policy only after successful Windows OpenGL context initialization.
- internal/graphicscommand/commandqueue.go: retain the upstream projection matrix
  dimensions separately from the truthful physical texture-size uniforms.

The OpenGL framebuffer viewport remains upstream's power-of-two size. This is
intentional: changing viewport/projection alters floating-point edge coverage.
Ebitengine 2.10's Kage bridge uses integer texel fetches. No texture sampling
resolution, animation clock, 60TPS update cadence, or visible layer is removed.
The window's default framebuffer keeps its original exact dimensions.

Validate with the independent raw orb/wave references, fixed-fixture whole-page
storage replay, hidden resource lifecycle checks and sequential/reversed runtime
measurements. Whole-page replay holds the engine atlas-migration frame constant;
it is not a continuous-animation or original-Rain acceptance result. Existing
unresolved original-reference pixels remain failures. RAM, commit and the engine
RGBA texture estimate are reported separately. See the parent VERIFICATION.md.

Run the local policy tests from the parent module:

```
go test github.com/hajimehoshi/ebiten/v2/internal/graphics
```

The Go host remains CGO_ENABLED=0. No patched files are written to GOMODCACHE.

## Borderless Windows native transitions

The GLFW Win32 path retains caption/thick-frame/minimize/maximize capabilities
for Rain's resizable borderless main window. WM_NCCALCSIZE keeps normal content
borderless and confines maximized client content to the monitor work area. The
initial frame is recalculated once after the HWND is registered, because the
CreateWindow NCCALCSIZE callback runs before the Window can be resolved.

Rain's custom-frame AdjustWindowRect wrappers omit the hidden nonclient margins;
ordinary decorated and fixed-size windows keep their existing sizing behavior.
The two rain_client_frame_windows files contain these helpers and regression
checks for four DPIs and maximized work areas, including negative coordinates.

Validate from the parent module with the GLFW TestRain tests and the opt-in
Rain UI independent-desktop window diagnostic. These establish native size,
state, target HWND and accepted transition requests, not perceived desktop
animation quality. No Windows global preference is modified.

## Deferred Windows gamepad database

Two additional runtime files are patched: `internal/gamepaddb/gamepaddb.go` and
`internal/gamepaddb/db_windows.go`. Windows retains the embedded database bytes,
then parses the default mappings under the existing mutex on the first mapping
query or explicit update. Other platforms keep their original eager startup.
Default mappings still precede custom overrides; malformed updates remain
atomic. No mapping, input consumer, rendering path or animation is removed.

`internal/gamepaddb/rain_deferred_windows_test.go` is an added local test, recorded
separately in `RAIN-UPSTREAM.json`. It checks all 875 original mappings, each
first-reader entry, update precedence, failure atomicity and concurrent loading.

Matched sequential and reversed hidden UI measurements consistently avoid about
3.8 MiB of startup Go allocation. They do not establish a consistent reduction
in total resident RAM, commit or CPU. All 80 single-engine-frame production
images are byte-identical before and after this change. See the parent
VERIFICATION.md for the limits of both comparisons.

## Completed command references

`internal/graphicscommand/command.go` clears a completed pooled command's
destination/source images, shader, vertex slice, uniform slice and debug caller.
It keeps the reusable command and numeric destination-region backing storage.
No queued command, shared data byte, submission order or frame cadence changes.

`internal/graphicscommand/rain_pool_test.go` checks that the completed owners are
released, shared contents stay untouched, region storage is reused and the
original 1024-command limit remains. Both added local tests and the existing
texture-policy test are recorded separately with hashes in RAIN-UPSTREAM.json.

The isolated overlay and production patch are identical after formatting.
80 full production Draw images remain exactly equal. Two matched sequential and
reversed measurements ended with about 10 and 16.5 MiB less private commit.
Windows reclaimed working sets unevenly, so those runs do not establish a
reliable resident-RAM reduction. Preserve the actual reports and their limits.

## Bounded transfer-buffer retention

Rain's one-time wallpaper/atlas uploads must not remain in the managed-byte
pool throughout later small glyph uploads. Released buffers larger than 4 MiB
are no longer retained, and all retained transfer buffers share an 8 MiB bound.
This retains the original 4 MiB/3.754 MiB shadow uploads across navigation;
the rejected 1 MiB/4 MiB limits increased repeated allocations in measurement.
The existing 31-entry count limit and FIFO eviction of released storage remain.
Checkout chooses the smallest sufficient retained buffer. Live command bytes,
output pixels, texture resolution and animation timing are unchanged.

Tests cover oversized backing allocations returned through short views,
best-fit reuse, byte/count bounds, cleared evicted references and concurrent
ownership release. Measurements and limits are recorded in the parent project
under verification/20261211-connectivity-fixed-resource.

## Regular-image direct pixel writer

NewImageFromPixelWriter fills the final padded upload of a new regular image.
It preserves the original source-atlas allocation, padding, texture type and
mipmap path; a trial unmanaged wallpaper constructor was rejected in pixel
checks. The writer may defer until the first frame, keeping its source alive
until it runs. On a writer panic, its untransferred storage and new backend
allocation are released. No queued or live command storage is reused early.

Rain uses this only for wallpapers beyond its 512-pixel atlas limit; tiny
wallpapers keep the previous upload path. JPEG conversion writes directly
into the final padded allocation instead of allocating another full RGBA
image first. Tests compare source pixels, alpha and padded row writes; native
checks compare 30 filter/scale cases and calibrate rounding against a second
unchanged original-path upload. Source pixels must match exactly and filtered
channel deltas must not exceed that measured original-path self-comparison.

## Consecutive color-attachment render passes

Consecutive draws into the same active color attachment now share a render
pass. Read-only source reuse keeps it open; an actual layout or transfer
dependency closes it before the existing image barrier. Uploads, readbacks,
target changes, invalid index ranges, submission and shutdown end the pass.
Color blending order, image resolution, shader data and the completion fence
remain unchanged. No extra frame queue or resource cache is added.

Native GPU tests compare 600 mixed target/pipeline/scissor/transfer draws to
the former unconditional-pass path with exact RGBA output. A separate test
covers repeated premultiplied-alpha blending, sampling the previous active
attachment, source updates, readback fences, invalid draws and final teardown.
Debug counters distinguish actual pass starts from safe consecutive reuse.

An opt-in RAIN_VULKAN_TIMING=1 diagnostic records bounded native call timing.
Normal calls do not read a clock or retain timing records. A separate small
pixel-upload-pool experiment was reverted because normal and reversed tests
did not establish a stable resident-memory or CPU benefit. Its evidence is
retained outside the engine, under verification/20261212-resource-latency-followup.

## Single owner for queued vertex arrays

Draw commands retain only their vertex-float count. Vertex bytes already belong
to the queue and merge eligibility compares shader, uniforms, target, sources
and blend state, never the old vertex view. Keeping a slice per draw retained
each obsolete array after queue growth, especially for antialiased live traffic
curves. Submission offsets, index rebasing, command order, geometry and shader
data are unchanged; the queue remains the sole owner of the vertex buffer.
Capacity growth now uses the same power-of-two sizes as existing demand-based
trimming, avoiding repeated intermediate copies of large antialiased batches.
No up-front reservation or additional global cache is introduced.

## Periodic command-buffer demand

The existing numeric command buffers now observe 480 completed queue frames
instead of 120 before trimming. A five-page navigation cycle can revisit an
antialiased traffic chart after the shorter window had already discarded its
storage. Reusing that storage avoids repeated large allocations and copies.
The peak-demand calculation, power-of-two trimming, minimum savings, draw
geometry, submission order and frame cadence are unchanged. Sustained lower
demand still releases excess capacity; no global cache or image owner is added.

The periodic-demand test covers 1800 completed frames with a large chart every
150 frames, followed by stable low demand and verified final release accounting.
Four matched 90-second real-TUN runs used the same saved theme, selected node
and hidden 1920x1080 page path. Mean simultaneous private-resident peaks fell
from 375.924 to 296.426 MiB; the larger candidate peak was still 332.551 MiB.
UI CPU means were 14.289 and 14.008 seconds. These short runs do not establish
long-session stability or visible-desktop compositor equivalence. Evidence is
in verification/20261213-resource-startup-followup/retention-live-abba.

## 2026-12-13: bounded geometry between complete draws

Submit a nonempty batch before the next complete draw would exceed 2 MiB
of vertex data or 512 KiB of indices. A single larger draw stays intact.
Reuse storage only after synchronous consumption on the render thread. An
intermediate submission does not present or release frame owners. Terminal
errors release queued references, suppress presentation and retain the error.
The existing vector paths, samples, uniforms and frame clock are unchanged.
`rain_geometry_test.go` covers boundaries and lifetime on success and failure.
The pixel overlay and measurements are in verification/20261213-stability-250.

## 2026-12-13: subpixel Bezier coverage

For long antialiased paths, omit a Bezier correction triangle only when its
three stencil-space vertices lie strictly between adjacent sample centers
on one axis, with a 1/8 pixel guard at each edge. Advance the current point
even when the correction is empty. Preserve the winding pass and all eight
coverage offsets. See `vector/rain_stencil_test.go` and `curve-v35/pixel-compare`.

## 2026-12-13: submission-local pixel transfers

Small RGBA writes up to 64 KiB can share disjoint regions of one coherent
384 KiB staging buffer per submission. Keep copy order, region offsets,
and exact-sized individual buffers for larger writes, overflow or allocation
fallback. Release the shared mapping after the fence and on shutdown. See
`TestPixelBatchBoundaryAndFenceRelease` and `TestPixelTransferRegionsAndCompletedOwners`.

## 2026-12-13: bounded subpath reuse

`vector.Path.Reset` clears retired subpaths. On multi-segment paths it releases
large buffers that are less than a quarter occupied. A single scratch segment
can alternate between short and long runs without reallocating. A moving discontinuity no
longer leaves a chart-sized allocation in each subpath of a pooled stroke
or deferred fill. Active commands, sample positions and pixel coverage are
unchanged. `TestRainMovingSubpathStorage` checks migration and steady reuse.

## 2026-12-13: indexed stencil endpoints

Use one vertex per rough fan endpoint. Preserve all indexed values, winding,
closing triangles, disconnected subpaths and all AA offsets. This reduces
intermediate render-thread waits at the existing geometry limit. The Bezier
pass is unchanged. See `TestRainStencilDisconnectedFans` and the native
comparison in `verification/20261213-stability-250/fan-v38/parity`.
