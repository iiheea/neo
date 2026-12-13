package maintenance

import "testing"

func TestVersionOrderIncludesPrereleaseIdentifiers(t *testing.T) {
	ordered := []string{"0.2.1-alpha", "0.2.1-alpha.1", "0.2.1-alpha.beta", "0.2.1-beta", "0.2.1-beta.2", "0.2.1-beta.11", "0.2.1-rc.5", "0.2.1-rc.6", "0.2.1-rc.10", "0.2.1", "0.2.2", "1.0.0"}
	for i, a := range ordered {
		for j, b := range ordered {
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := compareVersion(a, b); got != want {
				t.Errorf("%s vs %s: %d, want %d", a, b, got, want)
			}
		}
	}
	if compareVersion("v0.2.1-rc.5+one", "0.2.1-rc.5+two") != 0 {
		t.Fatal("build metadata changed precedence")
	}
}
