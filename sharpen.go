package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

// SharpenConfig controls a Gaussian unsharp mask. Radius is in (.1,10] source pixels,
// Amount is in [0,2], and Threshold and HaloLimit are in [0,1] linear luminance.
type SharpenConfig struct {
	Mode                                                Mode
	Radius, Amount, Threshold, HaloLimit, MinConfidence float64
	Protection                                          Protection
}

// Sharpen increases luminance detail with noise and halo safeguards.
type Sharpen struct{ config SharpenConfig }

// DefaultSharpenConfig selects conservative automatic sharpening.
func DefaultSharpenConfig() SharpenConfig {
	return SharpenConfig{Mode: Auto, Radius: .8, Amount: .4, Threshold: .01, HaloLimit: .03, MinConfidence: .8}
}

// NewSharpen constructs an adaptive or manual unsharp mask.
func NewSharpen(values ...SharpenConfig) (Sharpen, error) {
	c, err := configValue("Sharpen", DefaultSharpenConfig(), values)
	if err != nil {
		return Sharpen{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Sharpen{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Sharpen{}, err
	}
	if c.Radius <= .1 || !inRange(c.Radius, .1, 10) {
		return Sharpen{}, fmt.Errorf("radius must be in (.1,10]")
	}
	for _, v := range []struct {
		name      string
		value, hi float64
	}{
		{"amount", c.Amount, 2}, {"threshold", c.Threshold, 1}, {"halo limit", c.HaloLimit, 1}, {"minimum confidence", c.MinConfidence, 1},
	} {
		if err := field(v.name, v.value, 0, v.hi); err != nil {
			return Sharpen{}, err
		}
	}
	return Sharpen{config: c}, nil
}

// Config returns the configured unsharp mask.
func (f Sharpen) Config() SharpenConfig { return f.config }

// Apply sharpens luminance with a separable Gaussian blur weighted by source alpha.
func (f Sharpen) Apply(ctx context.Context, src image.Image) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	c := f.config
	d := Diagnostics{Filter: "Sharpen"}
	if c.Amount == 0 || b.Dx() == 1 && b.Dy() == 1 {
		return skip(ctx, src, d)
	}
	if c.Mode == Auto {
		noise, detail, err := sharpenEvidence(ctx, src)
		if err != nil {
			return Result{}, err
		}
		confidence := unit(.70 + .24*detail/max(detail+noise, 1e-8))
		if detail < .012 || noise > .6*detail || confidence < c.MinConfidence {
			return weakEstimate(ctx, src, d, confidence, "insufficient detail relative to estimated noise")
		}
		d.Confidence = &confidence
		c.Threshold = max(c.Threshold, 2.5*noise)
		c.Amount *= 1 - noise/detail
	}
	return applySharpen(ctx, src, b, c, d)
}

func sharpenEvidence(ctx context.Context, src image.Image) (float64, float64, error) {
	s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
	if err != nil {
		return 0, 0, err
	}
	var smooth, detail []float64
	for y := 1; y < s.height-1; y++ {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		for x := 1; x < s.width-1; x++ {
			i := y*s.width + x
			center, left, right, top, bottom := s.pixels[i], s.pixels[i-1], s.pixels[i+1], s.pixels[i-s.width], s.pixels[i+s.width]
			if min(center.alpha, left.alpha, right.alpha, top.alpha, bottom.alpha) < .8 {
				continue
			}
			a, b, c, d := left.luminance(), right.luminance(), top.luminance(), bottom.luminance()
			residual := center.luminance() - (a+b+c+d)/4
			gradient := math.Hypot(a-b, c-d)
			detail = append(detail, gradient)
			if gradient < .035 {
				smooth = append(smooth, residual)
			}
		}
	}
	if len(detail) < 32 {
		return 0, 0, nil
	}
	median(detail)
	if len(smooth) < 16 {
		return 0, quantile(.85, detail), nil
	}
	mid := median(smooth)
	for i, v := range smooth {
		smooth[i] = math.Abs(v - mid)
	}
	return 1.4826 * median(smooth), quantile(.85, detail), ctx.Err()
}

type luminanceAlpha struct{ y, alpha float64 }

func applySharpen(ctx context.Context, src image.Image, b image.Rectangle, c SharpenConfig, d Diagnostics) (Result, error) {
	w, h := b.Dx(), b.Dy()
	radius := int(math.Ceil(3 * c.Radius))
	kernel := make([]float64, 2*radius+1)
	var scale float64
	for i := range kernel {
		k := float64(i-radius) / c.Radius
		kernel[i] = math.Exp(-.5 * k * k)
		scale += kernel[i]
	}
	for i := range kernel {
		kernel[i] /= scale
	}

	// Keep only the rows that can contribute to the current vertical pass.
	rowCount := min(len(kernel), h)
	if w > int(^uint(0)>>1)/16/(2*rowCount) {
		return Result{}, fmt.Errorf("sharpening scratch size overflows")
	}
	type scanline struct{ raw, blurred []luminanceAlpha }
	rows := make([]scanline, rowCount)
	for i := range rows {
		rows[i] = scanline{make([]luminanceAlpha, w), make([]luminanceAlpha, w)}
	}
	load := func(y int) error {
		row := rows[y%rowCount]
		for x := range w {
			if x&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			p := linear(straightAt(src, b.Min.X+x, b.Min.Y+y))
			row.raw[x] = luminanceAlpha{p.luminance(), p.alpha}
		}
		for x := range w {
			if x&255 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			var p luminanceAlpha
			for i, weight := range kernel {
				q := row.raw[min(w-1, max(0, x+i-radius))]
				p.y += weight * q.y * q.alpha
				p.alpha += weight * q.alpha
			}
			row.blurred[x] = p
		}
		return nil
	}
	dst := image.NewNRGBA64(b)
	next := 0
	for y := range h {
		for next <= min(h-1, y+radius) {
			if err := load(next); err != nil {
				return Result{}, err
			}
			next++
		}
		for x := range w {
			if x&255 == 0 {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
			}
			at := straightAt(src, b.Min.X+x, b.Min.Y+y)
			center := rows[y%rowCount].raw[x]
			if center.alpha == 0 {
				dst.SetNRGBA64(b.Min.X+x, b.Min.Y+y, at)
				continue
			}
			var sum luminanceAlpha
			for i, weight := range kernel {
				q := rows[min(h-1, max(0, y+i-radius))%rowCount].blurred[x]
				sum.y += weight * q.y
				sum.alpha += weight * q.alpha
			}
			original := center.y
			residual := original - sum.y/sum.alpha
			if math.Abs(residual) > c.Threshold {
				lo, hi := original, original
				for j := max(0, y-1); j <= min(h-1, y+1); j++ {
					raw := rows[j%rowCount].raw
					for i := max(0, x-1); i <= min(w-1, x+1); i++ {
						if raw[i].alpha >= .5 {
							lo, hi = min(lo, raw[i].y), max(hi, raw[i].y)
						}
					}
				}
				boost := c.Amount * math.Copysign(math.Abs(residual)-c.Threshold, residual)
				boost /= 1 + 4*(hi-lo)
				target := clamp(original+boost, lo-c.HaloLimit, hi+c.HaloLimit)
				p := linear(at)
				p.rgb = p.withLuminance(target, c.Protection)
				updated := p.encodedExact()
				d.Applied = d.Applied || updated != at
				at = updated
			}
			dst.SetNRGBA64(b.Min.X+x, b.Min.Y+y, at)
		}
	}
	return finish(ctx, dst, d)
}
