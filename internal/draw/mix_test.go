package draw

import "testing"

// TestMixCSameOnEveryArch pins mixC to the product-then-sum result, so a
// published outlet temperature can't depend on the CPU: arm64 may fuse
// w*peak+out into one rounding (FMA), amd64 doesn't. creep-evening's
// masked draw sits on this boundary: 0.11×69.375 + 0.89×60.625 is
// 61.587500000000006 rounded per step, and published to 3 places it is
// 61.588; fused it fell to 61.587 on arm64.
func TestMixCSameOnEveryArch(t *testing.T) {
	hot, cool := 69.375, 60.625
	tanks := []TankAttribution{{PeakUsedC: &hot}, {PeakUsedC: &cool}}
	if got, want := mixC([]float64{0.11, 0.89}, tanks), 61.587500000000006; got != want {
		t.Errorf("mixC = %v, want %v", got, want)
	}
}
