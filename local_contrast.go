package filters

import (
	"context"
	"image"
	"math"
)

// Use current tonal contrast, but never estimate grain from a preview.
func (n Noise) Contrast(ctx context.Context, src image.Image) (blend, clarity float64) {
	b := src.Bounds()
	step := max(1, max(b.Dx(), b.Dy())/192)
	var sum, sq, count float64
	for y := b.Min.Y; y < b.Max.Y; y += step {
		if ctx.Err() != nil {
			return 0, 0
		}
		for x := b.Min.X; x < b.Max.X; x += step {
			p := decode(straightAt(src, x, y))
			if p.alpha == 0 {
				continue
			}
			v := math.Sqrt(p.y)
			sum += v
			sq += p.y
			count++
		}
	}
	if count < 64 {
		return 0, 0
	}
	sd := math.Sqrt(max(0, sq/count-math.Pow(sum/count, 2)))
	if sd < .005 {
		return 0, 0
	}
	clarity = .15 * unit((.38-sd)/.12)
	if !n.known {
		return 0, clarity * .5
	}
	noise := max(n.luma, n.chroma*.5)
	clarity *= unit((.025 - noise) / .017)
	if noise < .012 && sd < .22 && min(b.Dx(), b.Dy()) >= 64 {
		blend = .10 + .10*unit((.22-sd)/.16)
	}
	return blend, clarity
}

type maps [8][8][256]float64

func histograms(ctx context.Context, src image.Image) *maps {
	var m maps
	b := src.Bounds()
	for y := 0; y < b.Dy(); y++ {
		if ctx.Err() != nil {
			return nil
		}
		for x := 0; x < b.Dx(); x++ {
			p := decode(straightAt(src, b.Min.X+x, b.Min.Y+y))
			if p.alpha != 0 {
				m[y*8/b.Dy()][x*8/b.Dx()][int(p.y*255+.5)]++
			}
		}
	}
	for j := range m {
		for i := range m[j] {
			h := &m[j][i]
			var total, peak, excess float64
			for _, v := range h {
				total += v
				peak = max(peak, v)
			}
			if total < 64 || peak == total {
				for k := range h {
					h[k] = float64(k) / 255
				}
				continue
			}
			limit := 2 * total / 256
			for k, v := range h {
				h[k] = min(v, limit)
				excess += v - h[k]
			}
			// Redistribute fractional counts uniformly and anchor both endpoints.
			var cdf float64
			base := h[0] + excess/256
			for k, v := range h {
				cdf += v + excess/256
				h[k] = (cdf - base) / (total - base)
			}
		}
	}
	return &m
}
func (m *maps) target(b image.Rectangle, x, y int, v float64) float64 {
	axis := func(pos, size int) (int, float64) {
		u := max(0, min(7, (float64(pos)+.5)*8/float64(size)-.5))
		i := min(6, int(u))
		return i, u - float64(i)
	}
	i, u := axis(x-b.Min.X, b.Dx())
	j, w := axis(y-b.Min.Y, b.Dy())
	k := min(254, int(v*255))
	mix := func(a, b, t float64) float64 { return a + t*(b-a) }
	sample := func(x, y int) float64 {
		h := &m[y][x]
		return mix(h[k], h[k+1], v*255-float64(k))
	}
	return mix(mix(sample(i, j), sample(i+1, j), u), mix(sample(i, j+1), sample(i+1, j+1), u), w)
}
