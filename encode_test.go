package filters

import (
	"context"
	"image"
	"image/color"
	"math"
	"math/rand"
	"testing"
)

func TestEncodeInterpAccuracy(t *testing.T) {
	var worst, at float64
	check := func(x float64) {
		diff := math.Abs(encodeInterp(x)-encodeSRGB(x)) * 65535
		if math.IsNaN(diff) {
			t.Fatalf("NaN at %g", x)
		}
		if diff > worst {
			worst, at = diff, x
		}
	}
	rng := rand.New(rand.NewSource(42))
	for range 1_000_000 {
		check(rng.Float64())
	}
	for i := 0; i <= 1_000_000; i++ {
		check(float64(i) / 100_000_000)
	}
	for _, x := range []float64{-1, .0031308, math.Nextafter(1, 0), 1, 2} {
		check(x)
	}
	t.Logf("max error %.9f units at %.12g", worst, at)
	if worst > .5 {
		t.Fatal("error exceeds half a 16-bit unit")
	}
}

func TestLinearSRGBToSRGBExact(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(0, 0, 256, 256))
	for i := range 65536 {
		v := uint16(i)
		src.SetNRGBA64(i%256, i/256, color.NRGBA64{R: v, G: ^v, B: v ^ 123, A: v})
	}
	dst, err := LinearSRGBToSRGB(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(v uint16) uint16 { return quantize(encodeSRGB(float64(v) / 65535)) }
	for i := range 65536 {
		x, y := i%256, i/256
		c := src.NRGBA64At(x, y)
		want := color.NRGBA64{R: encode(c.R), G: encode(c.G), B: encode(c.B), A: c.A}
		if got := dst.NRGBA64At(x, y); got != want {
			t.Fatalf("input %d: got %v, want %v", i, got, want)
		}
	}
}

func TestMapPixelsEncoding(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var count, worst int
	for _, fn := range []func(int, int, rgb) rgb{
		func(_, _ int, p rgb) rgb { return rgb{p[0] * .7, p[1] * 1.2, p[2] * .3} },
		func(_, _ int, p rgb) rgb { return rgb{1 - p[0], 1 - p[1], 1 - p[2]} },
		func(x, y int, p rgb) rgb {
			f := float64(x+y) / 512
			return rgb{p[0] * f, p[1] * f, p[2] * f}
		},
	} {
		src := image.NewNRGBA64(image.Rect(0, 0, 256, 256))
		rng.Read(src.Pix)
		for i := 6; i < len(src.Pix); i += 8 * 32 {
			src.Pix[i], src.Pix[i+1] = 0, 0
		}
		out, err := mapPixels(context.Background(), src, Diagnostics{}, fn)
		if err != nil {
			t.Fatal(err)
		}
		for y := range 256 {
			for x := range 256 {
				c := src.NRGBA64At(x, y)
				got := out.Image.NRGBA64At(x, y)
				if got.A != c.A || (c.A == 0 && got != c) {
					t.Fatalf("alpha or transparent pixel changed at (%d,%d): %v -> %v", x, y, c, got)
				}
				want := c
				if c.A != 0 {
					p := linear(c)
					if q := fn(x, y, p.rgb); q != p.rgb {
						p.rgb = q
						want = p.encodedExact()
					}
				}
				for _, d := range [...]int{int(got.R) - int(want.R), int(got.G) - int(want.G), int(got.B) - int(want.B)} {
					if d != 0 {
						count++
						worst = max(worst, d, -d)
					}
				}
			}
		}
	}
	t.Logf("%d differing RGB channels, max difference %d", count, worst)
	if worst > 1 {
		t.Fatal("difference exceeds one 16-bit unit")
	}
}
