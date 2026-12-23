package filters

import "testing"

func TestSRGB16ToLinear(t *testing.T) {
	table := srgb16ToLinear()
	for i, got := range table {
		want := float32(decodeSRGB(float64(i) / 65535))
		if got != want {
			t.Fatalf("srgb16ToLinear()[%d] = %g, want %g", i, got, want)
		}
	}
}
