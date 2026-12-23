package filters

import (
	"context"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"math"
	"testing"
)

func TestEstimateControls(t *testing.T) {
	src := image.NewRGBA(image.Rect(8, 12, 168, 92))
	for y := 12; y < 92; y++ {
		for x := 8; x < 168; x++ {
			v := uint8(62 + x/2)
			src.SetRGBA(x, y, color.RGBA{v + 5, v, v - 4, 255})
		}
	}
	ctx := t.Context()
	tone, err := EstimateTone(ctx, src)
	if err != nil || !tone.Applicable || math.Round(100*tone.Exposure) != 21 || math.Round(100*tone.Contrast) != 24 {
		t.Fatal(tone, err)
	}
	for _, mode := range []NeutralPurpose{NeutralForBalance, NeutralForCast} {
		rgb, ok, err := EstimateNeutral(ctx, src, mode)
		if err != nil || !ok {
			t.Fatal(mode, rgb, err)
		}
		k, tint := EstimateWhiteBalance(rgb)
		if math.Round(k/50) != 97 || math.Round(tint) != -3 {
			t.Fatal(k, tint)
		}
		offsets := EstimateColorCast(rgb)
		for i, want := range []float64{-6, 1, 7} {
			if math.Round(1000*offsets[i]) != want {
				t.Fatal(offsets)
			}
		}
	}
	g, err := WhiteBalanceGains(NeutralKelvin, 0)
	if err != nil || g != [3]float64{1, 1, 1} {
		t.Fatal(g, err)
	}
	if _, err := WhiteBalanceGains(0, 0); err == nil {
		t.Fatal("invalid temperature accepted")
	}
}

func TestEstimateEmptyAndCancelled(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(3, 5, 80, 61))
	ctx := t.Context()
	if e, err := EstimateTone(ctx, src); err != nil || e.Applicable || len(e.Warnings) == 0 {
		t.Fatal(e, err)
	}
	if _, ok, err := EstimateNeutral(ctx, src, NeutralForBalance); err != nil || ok {
		t.Fatal(ok, err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	_, a := EstimateTone(ctx, src)
	_, _, b := EstimateNeutral(ctx, src, NeutralForCast)
	_, c := EstimateStraighten(ctx, src)
	_, d := DetectScanFrame(ctx, src)
	_, e := (FittedRotation{AngleDegrees: 14}).Apply(ctx, src)
	for i, err := range []error{a, b, c, d, e} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("operation %d: %v", i, err)
		}
	}
}

func TestFittedRotationSize(t *testing.T) {
	for _, size := range []image.Point{{120, 81}, {85, 128}, {91, 91}} {
		src := image.NewNRGBA(image.Rectangle{Max: size}.Add(image.Pt(2, 7)))
		draw.Draw(src, src.Bounds(), image.White, image.Point{}, draw.Src)
		for _, r := range []FittedRotation{{QuarterTurns: 1}, {QuarterTurns: -1, AngleDegrees: 12.34}, {AngleDegrees: 90}, {AngleDegrees: -45, KeepCanvas: true}, {AngleDegrees: 3.7}} {
			out, err := r.Apply(t.Context(), src)
			if err != nil {
				t.Fatal(err)
			}
			if got := out.Image.Bounds().Size(); got != r.OutputSize(size) {
				t.Fatal(size, r, got)
			}
		}
	}
}

func TestScanFrameMargin(t *testing.T) {
	src := image.NewNRGBA(image.Rect(10, 20, 510, 420))
	draw.Draw(src, src.Bounds(), image.Black, image.Point{}, draw.Src)
	inner := image.Rect(23, 20, 480, 398)
	draw.Draw(src, inner, image.White, image.Point{}, draw.Src)
	e, err := DetectScanFrame(t.Context(), src)
	if err != nil || e.Rect != inner || ScanCrop(e.Rect, src.Bounds()) != image.Rect(25, 20, 478, 396) {
		t.Fatal(e, err)
	}
}

func TestStraightenEstimateMatchesApply(t *testing.T) {
	src := tiltedStripes(480, 320, 3, false)
	e, err := EstimateStraighten(t.Context(), src)
	if err != nil || !e.Applicable {
		t.Fatal(e, err)
	}
	f, err := NewStraighten()
	if err != nil {
		t.Fatal(err)
	}
	out, err := f.Apply(t.Context(), src)
	d := out.Diagnostics
	if err != nil || !d.Applied || d.AngleDegrees == nil || *d.AngleDegrees != e.AngleDegrees || d.Confidence == nil || *d.Confidence != e.Confidence {
		t.Fatal(e, d, err)
	}
}

func BenchmarkEstimates(b *testing.B) {
	src := tiltedStripes(1024, 768, 3, false)
	ctx := b.Context()
	b.Run("Tone", func(b *testing.B) {
		for b.Loop() {
			_, _ = EstimateTone(ctx, src)
		}
	})
	b.Run("Neutral", func(b *testing.B) {
		for b.Loop() {
			_, _, _ = EstimateNeutral(ctx, src, NeutralForBalance)
		}
	})
	b.Run("Scan", func(b *testing.B) {
		for b.Loop() {
			_, _ = DetectScanFrame(ctx, src)
		}
	})
	b.Run("Straighten", func(b *testing.B) {
		for b.Loop() {
			_, _ = EstimateStraighten(ctx, src)
		}
	})
}
