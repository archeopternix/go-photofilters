package filters

import (
	"context"
	"image"
	"image/color"
	"math"
	"testing"
)

// Every benchmark uses this size. Large enough that per-pixel work
// dominates setup and call overhead.
const benchW, benchH = 2048, 2048

// tiltedStripes builds a high-contrast striped image tilted by tiltDeg.
// The edges give the auto-straighten estimator real evidence to vote on.
// asNRGBA selects *image.NRGBA (8-bit) instead of *image.NRGBA64 to
// exercise the other source path.
func tiltedStripes(w, h int, tiltDeg float64, asNRGBA bool) image.Image {
	sin, cos := math.Sincos(tiltDeg * math.Pi / 180)
	const period = 37.0
	pixel := func(x, y int) color.NRGBA64 {
		d := float64(x)*cos + float64(y)*sin
		v := uint16(0x1000)
		if int(math.Floor(d/period))&1 == 0 {
			v = 0xe000
		}
		// Small deterministic texture so gradients are not perfectly flat.
		v += uint16((x*7919 + y*104729) & 0xff)
		return color.NRGBA64{R: v, G: v, B: v, A: 0xffff}
	}

	if asNRGBA {
		dst := image.NewNRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				p := pixel(x, y)
				dst.SetNRGBA(x, y, color.NRGBA{
					R: uint8(p.R >> 8), G: uint8(p.G >> 8), B: uint8(p.B >> 8), A: 0xff,
				})
			}
		}
		return dst
	}

	dst := image.NewNRGBA64(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			dst.SetNRGBA64(x, y, pixel(x, y))
		}
	}
	return dst
}

// benchApply runs apply b.N times on src. Setup happens before ResetTimer.
func benchApply(b *testing.B, src image.Image, apply func(context.Context, image.Image) error) {
	b.Helper()
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := apply(ctx, src); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLinearSRGBToSRGB(b *testing.B) {
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := LinearSRGBToSRGB(ctx, s)
		return err
	})
}

func BenchmarkMappedSaturation(b *testing.B) {
	f, err := NewSaturation(SaturationConfig{Amount: -0.4})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false).(*image.NRGBA64)
	// Give the grayscale stripes chroma so every pixel needs encoding.
	for i := 2; i < len(src.Pix); i += 8 {
		src.Pix[i] ^= 0x80
	}
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := f.Apply(ctx, s)
		return err
	})
}

// --- Rotation: arbitrary angle, the suspected main hot path ---

func BenchmarkRotateBilinear(b *testing.B) {
	rot, err := NewRotate(RotateConfig{AngleDegrees: 33, Canvas: KeepCanvas, Interpolation: Bilinear})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := rot.Apply(ctx, s)
		return err
	})
}

func BenchmarkRotateBilinearExpand(b *testing.B) {
	rot, err := NewRotate(RotateConfig{AngleDegrees: 33, Canvas: ExpandCanvas, Interpolation: Bilinear})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := rot.Apply(ctx, s)
		return err
	})
}

func BenchmarkRotateBilinearNRGBA8(b *testing.B) {
	rot, err := NewRotate(RotateConfig{AngleDegrees: 33, Canvas: KeepCanvas, Interpolation: Bilinear})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, true)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := rot.Apply(ctx, s)
		return err
	})
}

func BenchmarkRotateNearest(b *testing.B) {
	rot, err := NewRotate(RotateConfig{AngleDegrees: 33, Canvas: KeepCanvas, Interpolation: NearestNeighbor})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := rot.Apply(ctx, s)
		return err
	})
}

// Exact 90-degree path: pixel indexing only, no resampling.
func BenchmarkRotate90(b *testing.B) {
	rot, err := NewRotate(RotateConfig{AngleDegrees: 90, Canvas: ExpandCanvas})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := rot.Apply(ctx, s)
		return err
	})
}

// --- Other filters that share renderGeometry / straightAt ---

func BenchmarkFlip(b *testing.B) {
	fl, err := NewFlip(FlipConfig{Horizontal: true})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := fl.Apply(ctx, s)
		return err
	})
}

func BenchmarkCrop(b *testing.B) {
	benchmarkCrop(b, false)
}

func BenchmarkCropNRGBA8(b *testing.B) {
	benchmarkCrop(b, true)
}

func benchmarkCrop(b *testing.B, asNRGBA bool) {
	cr, err := NewCrop(CropConfig{Rect: image.Rect(10, 10, benchW-10, benchH-10)})
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 0, asNRGBA)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := cr.Apply(ctx, s)
		return err
	})
}

// --- Straighten auto: the estimateTilt voting loop ---

func BenchmarkStraightenAuto(b *testing.B) {
	st, err := NewStraighten(DefaultStraightenConfig()) // MaxAngle 5
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 3, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := st.Apply(ctx, s)
		return err
	})
}

func BenchmarkStraightenAutoMaxAngle45(b *testing.B) {
	cfg := DefaultStraightenConfig()
	cfg.MaxAngle = 45
	st, err := NewStraighten(cfg)
	if err != nil {
		b.Fatal(err)
	}
	src := tiltedStripes(benchW, benchH, 3, false)
	benchApply(b, src, func(ctx context.Context, s image.Image) error {
		_, err := st.Apply(ctx, s)
		return err
	})
}
