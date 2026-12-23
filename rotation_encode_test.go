package filters

import (
	"context"
	"image"
	"image/color"
	"math"
	"math/rand"
	"testing"
)

func rgbDifferences(a, b color.NRGBA64) [3]int {
	abs := func(x, y uint16) int { return int(max(x, y) - min(x, y)) }
	return [3]int{abs(a.R, b.R), abs(a.G, b.G), abs(a.B, b.B)}
}

func TestLinearPixelEncoding(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	var counts [3]int
	var worst int
	for range 1_000_000 {
		p := linearPixel{rgb{rng.Float64(), rng.Float64(), rng.Float64()}, rng.Float64()}
		got, want := p.encoded(), p.encodedExact()
		if got.A != want.A {
			t.Fatalf("alpha mismatch for %v", p)
		}
		for i, d := range rgbDifferences(got, want) {
			if d != 0 {
				counts[i]++
				worst = max(worst, d)
			}
		}
	}
	t.Logf("differing RGB channels %v, total %d, max %d", counts, counts[0]+counts[1]+counts[2], worst)
	if worst > 1 {
		t.Fatal("encoding error exceeds one unit")
	}
}

func TestRotationEncoding(t *testing.T) {
	rng := rand.New(rand.NewSource(17))
	random := image.NewNRGBA64(image.Rect(0, 0, 97, 73))
	rng.Read(random.Pix)
	for i := 6; i < len(random.Pix); i += 32 {
		random.Pix[i], random.Pix[i+1] = 0, 0
	}
	// A positive interpolated alpha can still round to zero at output.
	faint := image.NewNRGBA64(random.Rect)
	rng.Read(faint.Pix)
	for i := 6; i < len(faint.Pix); i += 8 {
		faint.Pix[i], faint.Pix[i+1] = 0, faint.Pix[i+1]&1
	}
	sources := []image.Image{
		random, random.SubImage(image.Rect(7, 11, 90, 68)), faint,
		tiltedStripes(83, 65, 13, false), tiltedStripes(83, 65, 13, true),
	}
	var worst [3]int
	var transparent int
	for _, src := range sources {
		for _, angle := range []float64{0, 17, 33, 45, 90, -33} {
			for _, policy := range []CanvasPolicy{KeepCanvas, InscribedCrop, ExpandCanvas} {
				c := RotateConfig{AngleDegrees: angle, Canvas: policy, Interpolation: Bilinear}
				f, err := NewRotate(c)
				if err != nil {
					t.Fatal(err)
				}
				out, err := f.Apply(context.Background(), src)
				if err != nil {
					t.Fatal(err)
				}
				b := out.Image.Bounds()
				sin, cos := math.Sincos(angle * math.Pi / 180)
				for y := b.Min.Y; y < b.Max.Y; y++ {
					for x := b.Min.X; x < b.Max.X; x++ {
						got := out.Image.NRGBA64At(x, y)
						want := referenceRotationPixel(src, c, b, x, y, sin, cos)
						if want.A == 0 {
							transparent++
						}
						if got.A != want.A || (want.A == 0 && got != want) {
							t.Fatalf("%v angle %g canvas %v at (%d,%d): got %v, want %v", src.Bounds(), angle, policy, x, y, got, want)
						}
						for k, d := range rgbDifferences(got, want) {
							worst[k] = max(worst[k], d)
						}
					}
				}
			}
		}
	}
	t.Logf("max RGB differences %v, transparent pixels %d", worst, transparent)
	if transparent == 0 || max(worst[0], worst[1], worst[2]) > 1 {
		t.Fatal("rotation comparison failed")
	}
}

func referenceRotationPixel(src image.Image, c RotateConfig, out image.Rectangle, x, y int, sin, cos float64) color.NRGBA64 {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch c.AngleDegrees {
	case 0:
		return straightAt(src, x, y)
	case 90:
		x += (h - out.Dx()) / 2
		y += (w - out.Dy()) / 2
		if x < 0 || x >= h || y < 0 || y >= w {
			return c.Fill
		}
		return straightAt(src, b.Min.X+y, b.Min.Y+h-1-x)
	}
	dx, dy := float64(x)-float64(out.Dx()-1)/2, float64(y)-float64(out.Dy()-1)/2
	sx, sy := cos*dx+sin*dy+float64(w-1)/2, -sin*dx+cos*dy+float64(h-1)/2
	if c.Canvas == InscribedCrop {
		sx, sy = clamp(sx, 0, float64(w-1)), clamp(sy, 0, float64(h-1))
	}
	return resampleExactReference(src, b, c, sx, sy)
}

// Preserve the original sampler for rotation comparisons.
func resampleExactReference(src image.Image, b image.Rectangle, c RotateConfig, x, y float64) color.NRGBA64 {
	at := func(x, y int) color.NRGBA64 {
		if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
			return c.Fill
		}
		return straightAt(src, b.Min.X+x, b.Min.Y+y)
	}
	if c.Interpolation == NearestNeighbor {
		return at(int(math.Floor(x+.5)), int(math.Floor(y+.5)))
	}
	left, top := int(math.Floor(x)), int(math.Floor(y))
	fx, fy := x-float64(left), y-float64(top)
	var sum linearPixel
	for j, wy := range [2]float64{1 - fy, fy} {
		for i, wx := range [2]float64{1 - fx, fx} {
			p := linear(at(left+i, top+j))
			weight := wx * wy * p.alpha
			sum.alpha += weight
			for k, v := range p.rgb {
				sum.rgb[k] += v * weight
			}
		}
	}
	if sum.alpha == 0 {
		return color.NRGBA64{}
	}
	for k := range sum.rgb {
		sum.rgb[k] /= sum.alpha
	}
	return sum.encodedExact()
}
