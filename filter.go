// Package filters restores decoded sRGB photographs with composable image filters.
package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

// Filter applies a synchronous image operation without mutating its input.
type Filter interface {
	Apply(context.Context, image.Image) (Result, error)
}

// Result holds an independently owned image and details of the operation.
type Result struct {
	Image       *image.NRGBA64
	Diagnostics Diagnostics
}

// Diagnostics describes one operation. Confidence, when present, is heuristic.
// Crop is expressed in source coordinates. AngleDegrees is clockwise.
type Diagnostics struct {
	Filter       string
	Applied      bool
	Confidence   *float64
	Warnings     []string
	Crop         *image.Rectangle
	AngleDegrees *float64
}

// Mode selects explicit settings or estimation from the source image.
type Mode uint8

const (
	Manual Mode = iota
	Auto
)

// Protection controls how corrections handle values outside the output gamut.
type Protection uint8

const (
	ProtectGamut Protection = iota // Compress chroma or gains to stay in gamut.
	ClipGamut                      // Clamp channels independently.
)

func configValue[T any](name string, defaults T, values []T) (T, error) {
	switch len(values) {
	case 0:
		return defaults, nil
	case 1:
		return values[0], nil
	default:
		return defaults, fmt.Errorf("%s accepts at most one configuration", name)
	}
}

func inRange(x, lo, hi float64) bool  { return x >= lo && x <= hi }
func clamp(x, lo, hi float64) float64 { return min(hi, max(lo, x)) }
func unit(x float64) float64          { return clamp(x, 0, 1) }

func field(name string, value, lo, hi float64) error {
	if !inRange(value, lo, hi) {
		return fmt.Errorf("%s must be between %g and %g", name, lo, hi)
	}
	return nil
}

func validateMode(mode Mode) error {
	if mode > Auto {
		return fmt.Errorf("invalid mode %d", mode)
	}
	return nil
}

func validateProtection(policy Protection) error {
	if policy > ClipGamut {
		return fmt.Errorf("invalid gamut protection %d", policy)
	}
	return nil
}

func checkSize(width, height uint) error {
	maxInt := uint(^uint(0) >> 1)
	if width == 0 || height == 0 || width > maxInt/8 || height > maxInt/(8*width) {
		return fmt.Errorf("invalid image dimensions %d × %d", width, height)
	}
	return nil
}

func bounds(ctx context.Context, src image.Image) (image.Rectangle, error) {
	if ctx == nil {
		return image.Rectangle{}, fmt.Errorf("nil context")
	}
	if err := ctx.Err(); err != nil {
		return image.Rectangle{}, err
	}
	if src == nil {
		return image.Rectangle{}, fmt.Errorf("nil image")
	}
	b := src.Bounds()
	if b.Empty() {
		return image.Rectangle{}, fmt.Errorf("empty image bounds %v", b)
	}
	return b, checkSize(uint(b.Max.X)-uint(b.Min.X), uint(b.Max.Y)-uint(b.Min.Y))
}

func regionWithin(b, region image.Rectangle) (image.Rectangle, error) {
	if region.Empty() {
		return b, nil
	}
	region = b.Intersect(region)
	if region.Empty() {
		return image.Rectangle{}, fmt.Errorf("region does not intersect image")
	}
	return region, nil
}

func finish(ctx context.Context, dst *image.NRGBA64, d Diagnostics) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return Result{Image: dst, Diagnostics: d}, nil
}

func copyRegion(ctx context.Context, src image.Image, r image.Rectangle, origin image.Point, d Diagnostics) (Result, error) {
	dst := image.NewNRGBA64(image.Rectangle{Min: origin, Max: origin.Add(r.Size())})
	var err error
	switch src := src.(type) {
	case *image.NRGBA64:
		err = copyRowsNRGBA64(ctx, src, dst, r)
	case *image.NRGBA:
		err = copyRowsNRGBA(ctx, src, dst, r)
	default:
		err = copyRegionGeneric(ctx, src, dst, r)
	}
	if err != nil {
		return Result{}, err
	}
	return finish(ctx, dst, d)
}

func copyRowsNRGBA64(ctx context.Context, src, dst *image.NRGBA64, r image.Rectangle) error {
	origin := dst.Rect.Min
	n := 8 * r.Dx()
	for y := 0; y < r.Dy(); y++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		s := src.PixOffset(r.Min.X, r.Min.Y+y)
		d := dst.PixOffset(origin.X, origin.Y+y)
		copy(dst.Pix[d:d+n], src.Pix[s:s+n])
	}
	return nil
}

func copyRowsNRGBA(ctx context.Context, src *image.NRGBA, dst *image.NRGBA64, r image.Rectangle) error {
	origin := dst.Rect.Min
	n := 4 * r.Dx()
	for y := 0; y < r.Dy(); y++ {
		if y%64 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		si := src.PixOffset(r.Min.X, r.Min.Y+y)
		di := dst.PixOffset(origin.X, origin.Y+y)
		d := dst.Pix[di : di+2*n]
		for i, v := range src.Pix[si : si+n] {
			d[2*i] = v
			d[2*i+1] = v
		}
	}
	return nil
}

func copyRegionGeneric(ctx context.Context, src image.Image, dst *image.NRGBA64, r image.Rectangle) error {
	origin := dst.Rect.Min
	for y := 0; y < r.Dy(); y++ {
		for x := 0; x < r.Dx(); x++ {
			if (y*r.Dx()+x)&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			dst.SetNRGBA64(origin.X+x, origin.Y+y, straightAt(src, r.Min.X+x, r.Min.Y+y))
		}
	}
	return nil
}

func skip(ctx context.Context, src image.Image, d Diagnostics) (Result, error) {
	if _, ok := src.(*pointSource); ok {
		return Result{Diagnostics: d}, ctx.Err()
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	return copyRegion(ctx, src, b, b.Min, d)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func validateFinite(values ...float64) error {
	for _, v := range values {
		if !finite(v) {
			return fmt.Errorf("configuration values must be finite")
		}
	}
	return nil
}
