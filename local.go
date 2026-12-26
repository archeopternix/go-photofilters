package filters

import (
	"context"
	"fmt"
	"image"
	"image/color"
)

// ResidualLAB subtracts a* and b* offsets in shadows, midtones and highlights.
type ResidualLAB struct {
	Amount  float64
	Offsets [3][2]float64
}

// ChromaDenoise smooths chroma using a luminance-sensitive window.
type ChromaDenoise struct {
	Amount, RangeSigma float64
	Radius             int
}

// CLAHE is the blend fraction for local histogram equalization.
type CLAHE float64

func (s ResidualLAB) Apply(ctx context.Context, src image.Image) (Result, error) {
	for _, v := range s.Offsets {
		if !inRange(v[0], -8, 8) || !inRange(v[1], -12, 12) {
			return Result{}, fmt.Errorf("invalid Lab offsets")
		}
	}
	return applyLocal(ctx, src, s, "residual_lab", s.Amount)
}
func (s ChromaDenoise) Apply(ctx context.Context, src image.Image) (Result, error) {
	if s.Radius < 1 || s.Radius > 5 || !(s.RangeSigma > 0 && s.RangeSigma <= 1) {
		return Result{}, fmt.Errorf("invalid denoise window")
	}
	return applyLocal(ctx, src, s, "chroma_denoise", s.Amount)
}
func (s CLAHE) Apply(ctx context.Context, src image.Image) (Result, error) {
	return applyLocal(ctx, src, s, "clahe", float64(s))
}

type pixel struct {
	r, g, b, y float64
	alpha      uint16
}

func decode(c color.NRGBA64) pixel {
	p := linear(c).rgb
	return pixel{p[0], p[1], p[2], p.luminance(), c.A}
}

// Scale chroma toward gray if a channel would leave gamut.
func atY(y, r, b float64) (float64, float64, float64) {
	g := -(.2126*r + .0722*b) / .7152
	t := 1.
	if lo := min(r, g, b); lo < -y {
		t = -y / lo
	}
	if hi := max(r, g, b); hi > 1-y {
		t = min(t, (1-y)/hi)
	}
	return y + t*r, y + t*g, y + t*b
}

func applyLocal(ctx context.Context, src image.Image, filter Filter, name string, amount float64) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	if err := field("amount", amount, 0, 1); err != nil {
		return Result{}, err
	}
	d := Diagnostics{Filter: name}
	if amount == 0 {
		return skip(ctx, src, d)
	}
	dst := image.NewNRGBA64(b)
	var tiles *maps
	var window *rows
	switch s := filter.(type) {
	case CLAHE:
		tiles = histograms(ctx, src)
	case ChromaDenoise:
		window = newRows(b, s.Radius)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if window != nil {
			window.load(src, y)
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			c := straightAt(src, x, y)
			out := c
			if c.A != 0 {
				p := decode(c)
				var r, g, blue float64
				switch s := filter.(type) {
				case ResidualLAB:
					r, g, blue = s.correct(p)
				case ChromaDenoise:
					r, g, blue = window.smooth(x, y, p, s)
				case CLAHE:
					target := p.y + amount*(tiles.target(b, x, y, p.y)-p.y)
					scale := target / max(p.y, 1e-8)
					r, g, blue = atY(target, (p.r-p.y)*scale, (p.b-p.y)*scale)
				}
				out = linearPixel{rgb{r, g, blue}, float64(c.A) / 65535}.encodedExact()
			}
			dst.SetNRGBA64(x, y, out)
			d.Applied = d.Applied || out != c
		}
	}
	return Result{Image: dst, Diagnostics: d}, ctx.Err()
}
