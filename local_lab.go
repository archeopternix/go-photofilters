package filters

import (
	"context"
	"image"
	"math"
	"slices"
)

const delta = 6. / 29

func cie(v float64) float64 {
	if v > delta*delta*delta {
		return math.Cbrt(v)
	}
	return v/(3*delta*delta) + 4./29
}
func inverse(v float64) float64 {
	if v > delta {
		return v * v * v
	}
	return 3 * delta * delta * (v - 4./29)
}
func lab(p pixel) (float64, float64, float64) {
	x := cie((.4124564*p.r + .3575761*p.g + .1804375*p.b) / .95047)
	y := cie(.2126729*p.r + .7151522*p.g + .072175*p.b)
	z := cie((.0193339*p.r + .119192*p.g + .9503041*p.b) / 1.08883)
	return 116*y - 16, 500 * (x - y), 200 * (y - z)
}
func labRGB(l, a, b float64) rgb {
	fy := (l + 16) / 116
	x, y, z := .95047*inverse(fy+a/500), inverse(fy), 1.08883*inverse(fy-b/200)
	return rgb{3.2404542*x - 1.5371385*y - .4985314*z, -.969266*x + 1.8760108*y + .041556*z, .0556434*x - .2040259*y + 1.057225*z}
}

func (s ResidualLAB) correct(p pixel) (float64, float64, float64) {
	l, a, b := lab(p)
	u := min(2, max(0, l/25-1))
	i := min(1, int(u))
	w := s.Amount * unit(min(l, 100-l)/20)
	offset := func(k int) float64 {
		v := s.Offsets[i][k]
		return w * (v + (u-float64(i))*(s.Offsets[i+1][k]-v))
	}
	da, db := offset(0), offset(1)
	if da == 0 && db == 0 {
		return p.r, p.g, p.b
	}
	a -= da
	b -= db
	rgb := func(t float64) (float64, float64, float64) {
		v := labRGB(l, t*a, t*b)
		return v[0], v[1], v[2]
	}
	lo, hi, t := 0., 1., 1.
	for range 13 {
		r, g, b := rgb(t)
		if min(r, g, b) >= 0 && max(r, g, b) <= 1 {
			if t == 1 {
				return r, g, b
			}
			lo = t
		} else {
			hi = t
		}
		t = (lo + hi) / 2
	}
	return rgb(lo)
}
func upperMedian(v []float64) float64 { slices.Sort(v); return v[len(v)/2] }

// Estimate only after the global cast corrections have run.
func EstimateResidualLAB(ctx context.Context, src image.Image) ResidualLAB {
	var bands [3][2][]float64
	var counts [3]int
	b := src.Bounds()
	step := max(1, max(b.Dx(), b.Dy())/300)
	for y := b.Min.Y; y < b.Max.Y; y += step {
		if ctx.Err() != nil {
			return ResidualLAB{}
		}
		for x := b.Min.X; x < b.Max.X; x += step {
			p := decode(straightAt(src, x, y))
			l, a, c := lab(p)
			if p.alpha == 0 || l < 12 || l > 88 {
				continue
			}
			i := min(2, int(l/25-.5))
			counts[i]++
			if a*a+c*c <= 100 {
				bands[i][0] = append(bands[i][0], a)
				bands[i][1] = append(bands[i][1], c)
			}
		}
	}
	var offsets [3][2]float64
	for i, band := range bands {
		n := len(band[0])
		if n < max(32, counts[i]/20) {
			continue
		}
		a, c := upperMedian(band[0]), upperMedian(band[1])
		if math.Hypot(a, c) < .7 {
			continue
		}
		support := 0
		for j, v := range band[0] {
			if math.Hypot(v-a, band[1][j]-c) < 3 {
				support++
			}
		}
		if support*2 > n {
			offsets[i] = [2]float64{min(8, max(-8, a)), c}
		}
	}
	if offsets == [3][2]float64{} {
		return ResidualLAB{}
	}
	return ResidualLAB{Offsets: offsets, Amount: .45}
}
