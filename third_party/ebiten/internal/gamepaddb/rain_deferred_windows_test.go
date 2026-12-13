//go:build windows && !microsoftgdk

package gamepaddb

import (
	"bytes"
	"reflect"
	"sync"
	"testing"
)

func TestRainDeferredWindowsDatabase(t *testing.T) {
	if len(gamepadNames) != 0 || len(gamepadButtonMappings) != 0 || len(gamepadAxisMappings) != 0 || len(deferredMappingData) != 2 {
		t.Fatal("default maps were parsed before any mapping consumer")
	}
	expectedNames := map[string]string{}
	expectedButtons := map[string]map[StandardButton]mapping{}
	expectedAxes := map[string]map[StandardAxis]mapping{}
	for _, data := range [][]byte{controllerBytes_windows, additionalGLFWGamepads} {
		for line := range bytes.Lines(data) {
			id, name, buttons, axes, err := parseLine(string(line), platformWindows)
			if err != nil {
				t.Fatal(err)
			}
			if id != "" && (buttons != nil || axes != nil) {
				expectedNames[id] = name
				expectedButtons[id] = buttons
				expectedAxes[id] = axes
			}
		}
	}
	if len(expectedNames) < 500 {
		t.Fatal("incomplete original Windows database")
	}
	reset := func() {
		mappingsM.Lock()
		defer mappingsM.Unlock()
		gamepadNames = map[string]string{}
		gamepadButtonMappings = map[string]map[StandardButton]mapping{}
		gamepadAxisMappings = map[string]map[StandardAxis]mapping{}
		deferredMappingData = [][]byte{controllerBytes_windows, additionalGLFWGamepads}
	}
	identical := func() {
		t.Helper()
		if len(deferredMappingData) != 0 || !reflect.DeepEqual(gamepadNames, expectedNames) || !reflect.DeepEqual(gamepadButtonMappings, expectedButtons) || !reflect.DeepEqual(gamepadAxisMappings, expectedAxes) {
			t.Fatal("deferred mapping changed original database contents")
		}
	}
	const id = "78696e70757401000000000000000000"
	for _, entry := range []struct {
		name  string
		query func()
	}{
		{"name", func() {
			if Name(id) != "XInput Gamepad (GLFW)" {
				t.Fatal("name missing")
			}
		}},
		{"layout", func() {
			if !HasStandardLayoutMapping(id) {
				t.Fatal("layout missing")
			}
		}},
		{"axis", func() {
			if !StandardAxisMapping(id, StandardAxisLeftStickHorizontal).IsMapped() {
				t.Fatal("axis missing")
			}
		}},
		{"button", func() {
			if !StandardButtonMapping(id, StandardButtonRightBottom).IsMapped() {
				t.Fatal("button missing")
			}
		}},
	} {
		t.Run(entry.name, func(t *testing.T) { reset(); entry.query(); identical() })
	}
	t.Run("update-order-and-atomic-error", func(t *testing.T) {
		reset()
		line := id + ",Rain override,platform:Windows,a:b7,leftx:a1,\n"
		if err := Update([]byte(line)); err != nil {
			t.Fatal(err)
		}
		if Name(id) != "Rain override" || gamepadButtonMappings[id][StandardButtonRightBottom].Index != 7 || gamepadAxisMappings[id][StandardAxisLeftStickHorizontal].Index != 1 || len(gamepadNames) != len(expectedNames) {
			t.Fatal("user override precedence changed")
		}
		if err := Update([]byte(id + ",Unwanted,platform:Windows,a:b8,\ninvalid")); err == nil {
			t.Fatal("malformed update accepted")
		}
		if Name(id) != "Rain override" || gamepadButtonMappings[id][StandardButtonRightBottom].Index != 7 {
			t.Fatal("failed update modified existing database")
		}
	})
	t.Run("concurrent-first-use", func(t *testing.T) {
		reset()
		var wg sync.WaitGroup
		for i := 0; i < 32; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = Name(id)
				_ = HasStandardLayoutMapping(id)
				_ = StandardAxisMapping(id, StandardAxisLeftStickHorizontal)
				_ = StandardButtonMapping(id, StandardButtonRightBottom)
			}()
		}
		wg.Wait()
		identical()
	})
	t.Logf("all %d original device mappings are unchanged", len(expectedNames))
}
