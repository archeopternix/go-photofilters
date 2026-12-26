package filters

import (
	"context"
	"image"
	"image/color"
	"math"
	"sync"
)

type rgb [3]float64

type linearPixel struct {
	rgb
	alpha float64
}

func straightAt(src image.Image, x, y int) color.NRGBA64 {
	switch im := src.(type) {
	case *pointSource:
		return straightAt(im.Image, x, y)
	case maskedSource:
		return im.NRGBA64At(x, y)
	case *image.RGBA:
		// Opaque preview frames can be read directly without allocating a color per pixel.
		p := im.RGBAAt(x, y)
		if p.A == 255 {
			return color.NRGBA64{R: uint16(p.R) * 257, G: uint16(p.G) * 257, B: uint16(p.B) * 257, A: 65535}
		}
		return color.NRGBA64Model.Convert(p).(color.NRGBA64)
	case *image.NRGBA64:
		return im.NRGBA64At(x, y)
	case *image.NRGBA:
		p := im.NRGBAAt(x, y)
		return color.NRGBA64{R: uint16(p.R) * 257, G: uint16(p.G) * 257, B: uint16(p.B) * 257, A: uint16(p.A) * 257}
	default:
		switch p := src.At(x, y).(type) {
		case color.NRGBA:
			return color.NRGBA64{R: uint16(p.R) * 257, G: uint16(p.G) * 257, B: uint16(p.B) * 257, A: uint16(p.A) * 257}
		default:
			return color.NRGBA64Model.Convert(p).(color.NRGBA64)
		}
	}
}

func decodeSRGB(x float64) float64 {
	if x <= .04045 {
		return x / 12.92
	}
	return math.Pow((x+.055)/1.055, 2.4)
}

func encodeSRGB(x float64) float64 {
	x = unit(x)
	if x <= .0031308 {
		return 12.92 * x
	}
	return 1.055*math.Pow(x, 1/2.4) - .055
}

// Quantize directly from float64 to preserve exact integer conversions.
var linear16ToSRGB = sync.OnceValue(func() *[65536]uint16 {
	table := new([65536]uint16)
	for i := range table {
		table[i] = quantize(encodeSRGB(float64(i) / 65535))
	}
	return table
})

var encodeTable = sync.OnceValue(func() *[65536]float32 {
	table := new([65536]float32)
	for i := range table {
		table[i] = float32(encodeSRGB(float64(i) / 65535))
	}
	return table
})

func encodeInterp(x float64) float64 {
	return interpolateSRGB(encodeTable(), x)
}

func interpolateSRGB(table *[65536]float32, x float64) float64 {
	if x <= 0 || math.IsNaN(x) {
		return 0
	}
	if x >= 1 {
		return 1
	}
	pos := x * 65535
	i := int(pos)
	a, b := float64(table[i]), float64(table[i+1])
	return a + (b-a)*(pos-float64(i))
}

var srgb16ToLinear = sync.OnceValue(func() *[65536]float32 {
	table := new([65536]float32)
	for i := range table {
		table[i] = float32(decodeSRGB(float64(i) / 65535))
	}
	return table
})

func linear(c color.NRGBA64) linearPixel {
	table := srgb16ToLinear()
	return linearPixel{
		rgb:   rgb{float64(table[c.R]), float64(table[c.G]), float64(table[c.B])},
		alpha: float64(c.A) / 65535,
	}
}

func quantize(x float64) uint16 { return uint16(math.Round(unit(x) * 65535)) }

func (p linearPixel) encoded() color.NRGBA64 {
	table := encodeTable()
	return color.NRGBA64{
		R: quantize(interpolateSRGB(table, p.rgb[0])),
		G: quantize(interpolateSRGB(table, p.rgb[1])),
		B: quantize(interpolateSRGB(table, p.rgb[2])),
		A: quantize(p.alpha),
	}
}

// encodedExact is the reference implementation for tests and preserves sharpening's rounding.
func (p linearPixel) encodedExact() color.NRGBA64 {
	return color.NRGBA64{R: quantize(encodeSRGB(p.rgb[0])), G: quantize(encodeSRGB(p.rgb[1])), B: quantize(encodeSRGB(p.rgb[2])), A: quantize(p.alpha)}
}

func (p rgb) luminance() float64 { return .2126*p[0] + .7152*p[1] + .0722*p[2] }
func (p rgb) high() float64      { return max(p[0], p[1], p[2]) }
func (p rgb) low() float64       { return min(p[0], p[1], p[2]) }

func (p rgb) adjustChroma(y, factor float64, protection Protection) rgb {
	if protection == ProtectGamut {
		if p.high() > y {
			factor = min(factor, (1-y)/(p.high()-y))
		}
		if p.low() < y {
			factor = min(factor, y/(y-p.low()))
		}
	}
	return rgb{y + (p[0]-y)*factor, y + (p[1]-y)*factor, y + (p[2]-y)*factor}
}

func (p rgb) withLuminance(target float64, protection Protection) rgb {
	target = unit(target)
	y := p.luminance()
	if y == target {
		return p
	}
	if y < 1e-12 {
		return rgb{target, target, target}
	}
	// Keep luminance and hue while reducing chroma if the target is out of gamut.
	if protection == ProtectGamut {
		factor := target / y
		if p.high() > y {
			factor = min(factor, (1-target)/(p.high()-y))
		}
		return rgb{target + (p[0]-y)*factor, target + (p[1]-y)*factor, target + (p[2]-y)*factor}
	}
	return rgb{p[0] * target / y, p[1] * target / y, p[2] * target / y}
}

func (p rgb) withGains(gain rgb, protection Protection) rgb {
	q := rgb{p[0] * gain[0], p[1] * gain[1], p[2] * gain[2]}
	if protection == ProtectGamut && q.high() > 1 {
		// Limit the correction relative to the original pixel with one common blend.
		amount := 1.0
		for i, v := range q {
			if v > 1 {
				amount = min(amount, (1-p[i])/(v-p[i]))
			}
		}
		for i := range q {
			q[i] = p[i] + amount*(q[i]-p[i])
		}
	}
	return q
}

func mapPixels(ctx context.Context, src image.Image, d Diagnostics, fn func(x, y int, p rgb) rgb) (Result, error) {
	if probe, ok := src.(*pointSource); ok {
		probe.transform = fn
		return Result{Diagnostics: d}, ctx.Err()
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	dst := image.NewNRGBA64(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if ((y-b.Min.Y)*b.Dx()+x-b.Min.X)&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
			}
			c := straightAt(src, x, y)
			if c.A != 0 {
				p := linear(c)
				q := fn(x, y, p.rgb)
				if q != p.rgb {
					p.rgb = q
					updated := p.encoded()
					d.Applied = d.Applied || updated != c
					c = updated
				}
			}
			dst.SetNRGBA64(x, y, c)
		}
	}
	return finish(ctx, dst, d)
}

// LinearSRGBToSRGB encodes decoded, linear-light sRGB samples and preserves alpha.
func LinearSRGBToSRGB(ctx context.Context, src image.Image) (*image.NRGBA64, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return nil, err
	}
	dst := image.NewNRGBA64(b)
	table := linear16ToSRGB()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if ((y-b.Min.Y)*b.Dx()+x-b.Min.X)&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			c := straightAt(src, x, y)
			c.R = table[c.R]
			c.G = table[c.G]
			c.B = table[c.B]
			dst.SetNRGBA64(x, y, c)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return dst, nil
}
