package model

import "testing"

func TestNameRegionsRemainLabelsAndMatchSourcePrecedence(t *testing.T) {
	for name, want := range map[string]string{"🇯🇵 HK backup": "jp", "Hong Kong 03": "hk", "Finland": "other", "Australia in": "au", "West-US 02": "us", "xhongkongx": "other", "德国中转": "de", "JP Tokyo": "jp", "🇯🇵🇺🇸": "other", "🇯🇵🇯🇵": "jp", "sinus": "other", "Unidentified": "other"} {
		if got := NameRegion(name); got != want {
			t.Errorf("%s: got %s want %s", name, got, want)
		}
	}
}
