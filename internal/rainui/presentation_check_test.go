package rainui

import "testing"

func TestPresentationCheckRejectsMissingPresentAndCPUFallback(t *testing.T) {
	valid := func() map[string]any {
		return map[string]any{"active": true, "hidden_present_test_enabled": true, "opengl_fallback": false,
			"gpu_shared_presents": uint64(75), "presentation_readbacks": uint64(0), "layered_presents": uint64(0),
			"shared_width": uint64(1280), "shared_height": uint64(800)}
	}
	if err := validatePresentationSample(valid(), 1); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"active", "hidden_present_test_enabled", "opengl_fallback", "gpu_shared_presents", "presentation_readbacks", "layered_presents", "shared_width", "shared_height"} {
		t.Run(field, func(t *testing.T) {
			driver := valid()
			switch field {
			case "active", "hidden_present_test_enabled":
				driver[field] = false
			case "opengl_fallback":
				driver[field] = true
			case "presentation_readbacks", "layered_presents":
				driver[field] = uint64(1)
			default:
				driver[field] = uint64(0)
			}
			if err := validatePresentationSample(driver, 1); err == nil {
				t.Fatal("invalid presentation evidence was accepted")
			}
		})
	}
	if err := validatePresentationSample(valid(), 75); err == nil {
		t.Fatal("stalled presentation counter was accepted")
	}
}

func TestRuntimePresentationAcceptsStaticStagesButRejectsMissingTransport(t *testing.T) {
	sample := func(count uint64) runtimeSample {
		return runtimeSample{Name: "stage", Vulkan: map[string]any{
			"active": true, "hidden_present_test_enabled": true, "opengl_fallback": false,
			"gpu_shared_presents": count, "presentation_readbacks": uint64(0), "layered_presents": uint64(0),
			"shared_width": uint64(1280), "shared_height": uint64(800),
		}}
	}
	if err := validateRuntimePresentation([]runtimeSample{sample(10), sample(10), sample(15)}); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range [][]runtimeSample{nil, {sample(0)}, {sample(10), sample(9)}} {
		if err := validateRuntimePresentation(invalid); err == nil {
			t.Fatal("missing or reset presentation was accepted")
		}
	}
	bad := sample(10)
	bad.Vulkan["presentation_readbacks"] = uint64(1)
	if err := validateRuntimePresentation([]runtimeSample{bad}); err == nil {
		t.Fatal("CPU transfer was accepted as shared-only presentation")
	}
	if err := Run(t.TempDir(), Options{MeasurePresentation: true}); err == nil {
		t.Fatal("presenting outside isolated performance mode was accepted")
	}
}
