package filters

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
)

// FittedRotation applies an exact expanded quarter turn before a fine
// rotation. The fine step crops to the original aspect unless KeepCanvas
// is set, in which case uncovered corners are opaque black.
type FittedRotation struct {
	QuarterTurns int
	AngleDegrees float64
	KeepCanvas   bool
}

// OutputSize predicts the dimensions without allocating a raster.
func (r FittedRotation) OutputSize(size image.Point) image.Point {
	if r.QuarterTurns%2 != 0 {
		size = image.Pt(size.Y, size.X)
	}
	if r.KeepCanvas {
		return size
	}
	return InscribedRect(image.Rectangle{Max: size}, r.AngleDegrees).Size()
}

// Apply uses the same rotation and crop kernels as Rotate and Crop.
func (r FittedRotation) Apply(ctx context.Context, src image.Image) (Result, error) {
	if r.QuarterTurns < -2 || r.QuarterTurns > 2 {
		return Result{}, fmt.Errorf("quarter turns must be between -2 and 2")
	}
	cfg := DefaultRotateConfig()
	cfg.AngleDegrees = r.AngleDegrees
	cfg.Canvas = KeepCanvas
	cfg.Fill = color.NRGBA64{A: 65535}
	fine, err := NewRotate(cfg)
	if err != nil {
		return Result{}, err
	}
	if r.QuarterTurns != 0 {
		q := DefaultRotateConfig()
		q.AngleDegrees = float64(r.QuarterTurns * 90)
		q.Canvas = ExpandCanvas
		turn, err := NewRotate(q)
		if err != nil {
			return Result{}, err
		}
		out, err := turn.Apply(ctx, src)
		if err != nil || r.AngleDegrees == 0 {
			return out, err
		}
		src = out.Image
	}
	out, err := fine.Apply(ctx, src)
	if err != nil || r.KeepCanvas {
		return out, err
	}
	frame := InscribedRect(out.Image.Bounds(), r.AngleDegrees)
	if frame == out.Image.Bounds() {
		return out, nil
	}
	crop, err := NewCrop(CropConfig{Rect: frame})
	if err != nil {
		return Result{}, err
	}
	result, err := crop.Apply(ctx, out.Image)
	result.Diagnostics = out.Diagnostics
	result.Diagnostics.Crop = &frame
	return result, err
}

// InscribedRect constrains both inverse-rotated corner coordinates to valid
// pixel centers. Matching the input parity keeps the crop exactly centered.
func InscribedRect(b image.Rectangle, degrees float64) image.Rectangle {
	if b.Empty() || math.Mod(degrees, 180) == 0 {
		return b
	}
	// Exact quarter turns exchange axes without interpolation. Round the
	// shorter dimension to the nearest pixel after fitting the longer one.
	if math.Mod(degrees, 90) == 0 {
		w, h := b.Dx(), b.Dy()
		factor := float64(min(w, h)) / float64(max(w, h))
		size := image.Pt(max(1, int(math.Round(float64(w)*factor))), max(1, int(math.Round(float64(h)*factor))))
		p := b.Min.Add(b.Size().Sub(size).Div(2))
		return image.Rectangle{Min: p, Max: p.Add(size)}
	}
	s, c := math.Sincos(degrees * math.Pi / 180)
	s, c = math.Abs(s), math.Abs(c)
	if c < 1e-12 {
		c = 0
	}
	w, h := float64(b.Dx()-1), float64(b.Dy()-1)
	scale := 1.0
	if x := w*c + h*s; x > 0 {
		scale = min(scale, w/x)
	}
	if y := h*c + w*s; y > 0 {
		scale = min(scale, h/y)
	}
	dx, dy := min((b.Dx()-1)/2, int(math.Ceil((1-scale)*w/2-1e-10))), min((b.Dy()-1)/2, int(math.Ceil((1-scale)*h/2-1e-10)))
	return image.Rect(b.Min.X+dx, b.Min.Y+dy, b.Max.X-dx, b.Max.Y-dy)
}
