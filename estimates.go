package filters

import (
	"context"
	"fmt"
	"image"
	"math"
	"sort"
)

// The 8-bit path uses exact doubles to keep histogram bin boundaries stable.
var analysisLinear8 = func() (table [256]float64) {
	for i := range table {
		table[i] = decodeSRGB(float64(i) / 255)
	}
	return
}()

func opaqueLinear(src image.Image, x, y int) (float64, float64, float64, bool) {
	if rgba, ok := src.(*image.RGBA); ok {
		p := rgba.RGBAAt(x, y)
		return analysisLinear8[p.R], analysisLinear8[p.G], analysisLinear8[p.B], p.A == 255
	}
	p := straightAt(src, x, y)
	if p.A != 65535 {
		return 0, 0, 0, false
	}
	table := srgb16ToLinear()
	return float64(table[p.R]), float64(table[p.G]), float64(table[p.B]), true
}

// ToneEstimate describes continuous adjustments before editor-specific rounding.
type ToneEstimate struct {
	Exposure, Contrast, Shadows, Highlights float64
	Applicable                              bool
	Warnings                                []string
}

// EstimateTone measures opaque sRGB pixels, excluding clipped margins.
func EstimateTone(ctx context.Context, src image.Image) (ToneEstimate, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return ToneEstimate{}, err
	}
	var hist [4096]int
	count := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if ctx.Err() != nil {
			return ToneEstimate{}, ctx.Err()
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, blue, ok := opaqueLinear(src, x, y)
			if !ok {
				continue
			}
			lum := .2126*r + .7152*g + .0722*blue
			if lum < .004 || lum > .99 {
				continue
			}
			hist[int(lum*4095+.5)]++
			count++
		}
	}
	percentile := func(percent int) float64 {
		target := (count - 1) * percent / 100
		for i, n := range hist {
			target -= n
			if target < 0 {
				return float64(i) / 4095
			}
		}
		return 1
	}
	if count < 32 || count < b.Dx()*b.Dy()/20 || percentile(95)-percentile(5) < .025 {
		return ToneEstimate{Warnings: []string{"insufficient tonal detail"}}, ctx.Err()
	}
	// Move partway toward middle gray, limiting brightening to preserve
	// highlight detail. Estimate remaining corrections after exposure.
	ev := max(-1., min(1., .65*math.Log2(.18/percentile(50))))
	if ev > 0 {
		ev = min(ev, max(0., math.Log2(.96/percentile(95))))
	}
	if math.Abs(ev) < .08 {
		ev = 0
	}
	scaled := func(p int) float64 { return min(1., percentile(p)*math.Exp2(ev)) }
	lo, hi := scaled(5), scaled(95)
	shadow, highlight := 0., 0.
	if scaled(30)-lo > .012 {
		shadow = min(.6, max(0., (.12-scaled(30))*4))
	}
	if hi-scaled(70) > .012 {
		highlight = min(.6, max(0., (scaled(70)-.58)*1.6))
	}

	return ToneEstimate{Exposure: ev, Contrast: max(0., min(.35, (.58-(hi-lo))*.7)), Shadows: shadow, Highlights: highlight, Applicable: true}, ctx.Err()
}

// NeutralPurpose selects the agreement required of low-chroma midtones.
type NeutralPurpose uint8

const (
	NeutralForBalance NeutralPurpose = iota
	NeutralForCast
)

// EstimateNeutral returns linear RGB and whether the samples agree across
// the frame. Additive corrections require tighter agreement than gains.
func EstimateNeutral(ctx context.Context, src image.Image, purpose NeutralPurpose) ([3]float64, bool, error) {
	var zero [3]float64
	b, err := bounds(ctx, src)
	if err != nil {
		return zero, false, err
	}
	chroma, scatter := .55, .22
	switch purpose {
	case NeutralForCast:
		chroma, scatter = .28, .12
	case NeutralForBalance:
	default:
		return zero, false, fmt.Errorf("unknown neutral purpose %d", purpose)
	}
	step := max(1, (max(b.Dx(), b.Dy())+255)/256)
	// Each axis contributes at most 256 samples. Reserve the four
	// independent sort ranges once, even on a large neutral image.
	capacity := ((b.Dx() + step - 1) / step) * ((b.Dy() + step - 1) / step)
	samples := make([]float64, 4*capacity)
	var ratios [3][]float64
	for i := range ratios {
		start := i * capacity
		ratios[i] = samples[start : start : start+capacity]
	}
	luminances := samples[3*capacity : 3*capacity]
	var seen, quadrants int
	low, high := 1., 0.
	for y := b.Min.Y; y < b.Max.Y; y += step {
		if err := ctx.Err(); err != nil {
			return zero, false, err
		}
		for x := b.Min.X; x < b.Max.X; x += step {
			r, g, blue, ok := opaqueLinear(src, x, y)
			if !ok {
				continue
			}
			lum := .2126*r + .7152*g + .0722*blue
			if lum < .06 || lum > .8 || max(r, g, blue) > .96 {
				continue
			}
			seen++
			if max(r, g, blue)-min(r, g, blue) > chroma*lum {
				continue
			}
			quadrants |= 1 << uint(2*(2*(y-b.Min.Y)/b.Dy())+2*(x-b.Min.X)/b.Dx())
			low, high = min(low, lum), max(high, lum)
			luminances = append(luminances, lum)
			for i, c := range [3]float64{r, g, blue} {
				ratios[i] = append(ratios[i], c/lum)
			}
		}
	}
	n := len(luminances)
	if n < 24 || n*16 < seen || quadrants&(quadrants-1) == 0 || high-low < .035 {
		return zero, false, ctx.Err()
	}
	var result [3]float64
	// Reject mixed illuminants with widely scattered channel ratios.
	for i := range result {
		values := ratios[i]
		sort.Float64s(values)
		if values[n*3/4]-values[n/4] > scatter {
			return zero, false, ctx.Err()
		}
		result[i] = values[n/2]
	}
	sort.Float64s(luminances)
	for i := range result {
		result[i] *= luminances[n/2]
	}
	return result, true, ctx.Err()
}

// NeutralKelvin is the identity temperature for developed sRGB, independent of RAW gains.
const NeutralKelvin = 5500

// Reciprocal temperature approximates the red/blue shift of an illuminant.
// The two effective wavelengths give a log ratio slope of about 7600 K.
// Preserve the luminance of a neutral patch and use green for tint.
const halfSlope = 3800.
const tintScale = .003

// WhiteBalanceGains returns luminance-normalized RGB multipliers for
// temperature in kelvin and tint in the range [-100,100].
func WhiteBalanceGains(kelvin, tint int) ([3]float64, error) {
	if kelvin < 2500 || kelvin > 8500 || tint < -100 || tint > 100 {
		return [3]float64{}, fmt.Errorf("temperature or tint outside supported range")
	}
	d := halfSlope * (1./NeutralKelvin - 1/float64(kelvin))
	g := [3]float64{math.Exp(d), math.Exp(-tintScale * float64(tint)), math.Exp(-d)}
	y := .2126*g[0] + .7152*g[1] + .0722*g[2]
	for i := range g {
		g[i] /= y
	}
	return g, nil
}

// EstimateWhiteBalance inverts WhiteBalanceGains for a positive linear
// neutral sample. The result is unrounded within the supported limits.
func EstimateWhiteBalance(sample [3]float64) (kelvin, tint float64) {
	if min(sample[0], sample[1], sample[2]) <= 0 || validateFinite(sample[:]...) != nil {
		return NeutralKelvin, 0
	}
	r, g, b := sample[0], sample[1], sample[2]
	reciprocal := 1./NeutralKelvin + math.Log(r/b)/(2*halfSlope)
	k := 1 / max(1./8500, reciprocal)
	tint = math.Log(g/math.Sqrt(r*b)) / tintScale

	return clamp(k, 2500, 8500), clamp(tint, -100, 100)
}

// EstimateColorCast returns additive linear RGB offsets for a neutral sample.
func EstimateColorCast(rgb [3]float64) [3]float64 {
	y := .2126*rgb[0] + .7152*rgb[1] + .0722*rgb[2]
	var result [3]float64
	// Scale all channels together to preserve luminance. Bound the largest
	// additive correction to avoid tinting shadows in bright scenes.
	spread := max(math.Abs(y-rgb[0]), math.Abs(y-rgb[1]), math.Abs(y-rgb[2]))
	if spread < .003 {
		return result
	}
	gain := min(500., 16/spread)
	for i, v := range rgb {
		result[i] = (gain * (y - v)) / 1000
	}
	return result
}
