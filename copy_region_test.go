package filters

import (
	"context"
	"image"
	"image/color"
	"math/rand"
	"testing"
)

func TestCopyRegionRows(t *testing.T) {
	type hideType struct{ image.Image }
	check := func(src image.Image, r image.Rectangle, origin image.Point) {
		t.Helper()
		ctx := context.Background()
		got, err := copyRegion(ctx, src, r, origin, Diagnostics{})
		if err != nil {
			t.Fatal(err)
		}
		want, err := copyRegion(ctx, hideType{src}, r, origin, Diagnostics{})
		if err != nil {
			t.Fatal(err)
		}
		for y := origin.Y; y < origin.Y+r.Dy(); y++ {
			for x := origin.X; x < origin.X+r.Dx(); x++ {
				a, b := got.Image.NRGBA64At(x, y), want.Image.NRGBA64At(x, y)
				if a != b {
					t.Fatalf("%T at (%d,%d): got %v, want %v", src, x, y, a, b)
				}
			}
		}
	}

	rng := rand.New(rand.NewSource(42))
	parent := image.NewNRGBA(image.Rect(0, 0, 107, 163))
	sub := image.Rect(7, 9, 100, 155)
	r := image.Rect(13, 17, 91, 150)
	origin := image.Pt(-5, 23)
	for range 5 {
		rng.Read(parent.Pix)
		check(parent, parent.Rect, image.Point{})
		check(parent.SubImage(sub), r, origin)
	}
	parent64 := image.NewNRGBA64(parent.Rect)
	rng.Read(parent64.Pix)
	check(parent64.SubImage(sub), r, origin)

	all := image.NewNRGBA(image.Rect(0, 0, 256, 1))
	for x := range 256 {
		v := uint8(x)
		all.SetNRGBA(x, 0, color.NRGBA{R: v, G: 255 - v, B: v ^ 85, A: v})
	}
	check(all, all.Rect, image.Point{})
}

func TestCopyRowsNRGBACancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := image.Rect(0, 0, 2, 2)
	if err := copyRowsNRGBA(ctx, image.NewNRGBA(r), image.NewNRGBA64(r), r); err != context.Canceled {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}
