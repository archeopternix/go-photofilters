package filters

import (
	"context"
	"image"
	"image/color"
	"math"
)

// maskMean computes a separable box mean with reflected edges.
func maskMean(ctx context.Context, p []float32, w, r int) []float32 {
	h := len(p) / w
	pass := func(src, dst []float32, n, lines, step, offset int) {
		for line := 0; line < lines && ctx.Err() == nil; line++ {
			at := func(i int) float64 {
				i %= 2 * n
				if i < 0 {
					i += 2 * n
				}
				if i >= n {
					i = 2*n - 1 - i
				}
				return float64(src[line*offset+i*step])
			}
			var sum float64
			for i := -r; i <= r; i++ {
				sum += at(i)
			}
			for i := range n {
				dst[line*offset+i*step] = float32(sum / float64(2*r+1))
				sum += at(i+r+1) - at(i-r)
			}
		}
	}
	tmp, out := make([]float32, len(p)), make([]float32, len(p))
	pass(p, tmp, w, h, 1, w)
	pass(tmp, out, h, w, w, 1)
	return out
}

func refineMask(ctx context.Context, src image.Image, m *image.Gray16, c FeatherConfig, warn func(string)) (*image.Gray16, error) {
	b := m.Rect
	w, h := b.Dx(), b.Dy()
	p := make([]float32, w*h)
	for y := range h {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := range w {
			p[y*w+x] = float32(m.Gray16At(x+b.Min.X, y+b.Min.Y).Y) / 65535
		}
	}
	if r := c.ClosePixels; r > 0 {
		binary := make([]float32, len(p))
		for i, v := range p {
			if v >= .5 {
				binary[i] = 1
			}
		}
		dilated := maskMean(ctx, binary, w, r)
		for i, v := range dilated {
			if v > 0 {
				dilated[i] = 1
			}
		}
		closed := maskMean(ctx, dilated, w, r)
		for i, v := range closed {
			if v == 1 && binary[i] == 0 {
				p[i] = 1
			}
		}
	}

	width := float32(c.WidthFraction * float64(min(w, h)))
	if c.Method != FeatherNone && width < 1 {
		width = 1
		warn("feather width clamped to one pixel")
	}
	switch c.Method {
	case FeatherGaussian:
		// Three box passes approximate a Gaussian with sigma = width/4.
		r := max(1, int(math.Round(float64(width)/4-.5)))
		for range 3 {
			p = maskMean(ctx, p, w, r)
		}
	case FeatherDistance:
		distanceRamp(ctx, p, w, width)
	case FeatherGuided:
		q, ok := guidedMask(ctx, src, p, c)
		if ok {
			p = q
		} else {
			warn("guided mask changed too much; using distance feathering")
			distanceRamp(ctx, p, w, width)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := image.NewGray16(b)
	for i, v := range p {
		out.SetGray16(b.Min.X+i%w, b.Min.Y+i/w, color.Gray16{Y: quantize(float64(v))})
	}
	return out, nil
}

// Propagate distances to the nearest threshold crossing in both directions.
func distanceRamp(ctx context.Context, p []float32, w int, width float32) {
	d := make([]float32, len(p))
	for i := range d {
		d[i] = width
	}
	for _, step := range []int{1, -1} {
		for j := range p {
			i := j
			if step < 0 {
				i = len(p) - 1 - j
			}
			if j%w == 0 && ctx.Err() != nil {
				return
			}
			relax := func(k int, cost float32) {
				if k < 0 || k >= len(p) {
					return
				}
				if (p[i] >= .5) != (p[k] >= .5) {
					d[i] = min(d[i], cost/2)
				} else {
					d[i] = min(d[i], d[k]+cost)
				}
			}
			relax(i-w*step, 1)
			if i/w == (i-step)/w && i-step >= 0 {
				relax(i-step, 1)
			}
			if i%w > 0 {
				relax(i-w*step-1, math.Sqrt2)
			}
			if i%w < w-1 {
				relax(i-w*step+1, math.Sqrt2)
			}
		}
	}
	for i, v := range p {
		t := min(.5, d[i]/width)
		if v < .5 {
			t = -t
		}
		p[i] = .5 + t
	}
}

// Fit a local linear model of the mask against log luminance.
func guidedMask(ctx context.Context, src image.Image, p []float32, c FeatherConfig) ([]float32, bool) {
	b := src.Bounds()
	w := b.Dx()
	mean := func(a []float32) []float32 { return maskMean(ctx, a, w, c.Radius) }
	guide, gg, gp := make([]float32, len(p)), make([]float32, len(p)), make([]float32, len(p))
	for i, v := range p {
		if i%w == 0 && ctx.Err() != nil {
			return nil, false
		}
		y := linear(straightAt(src, b.Min.X+i%w, b.Min.Y+i/w)).luminance()
		g := float32(math.Log1p(255*y) / math.Log(256))
		guide[i], gg[i], gp[i] = g, g*g, g*v
	}
	gbar, pbar := mean(guide), mean(p)
	a, offset := mean(gp), mean(gg)
	for i, g := range gbar {
		variance := max(0, offset[i]-g*g)
		a[i] = float32(float64(a[i]-g*pbar[i]) / (float64(variance) + c.Epsilon))
		offset[i] = pbar[i] - a[i]*g
	}
	a, offset = mean(a), mean(offset)
	var area, change float64
	for i, v := range p {
		q := unit(float64(a[i]*guide[i] + offset[i]))
		area += float64(v)
		change += math.Abs(q - float64(v))
		a[i] = float32(q)
	}
	return a, change <= area*.25
}

// analysisMask removes boundary samples without changing render coverage.
func analysisMask(ctx context.Context, m *image.Gray16, radius int) (*image.Gray16, error) {
	if radius == 0 {
		return m, nil
	}
	b := m.Rect
	w := b.Dx()
	binary := make([]float32, w*b.Dy())
	for i := range binary {
		if i%w == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if m.Gray16At(b.Min.X+i%w, b.Min.Y+i/w).Y != 0 {
			binary[i] = 1
		}
	}
	coverage := maskMean(ctx, binary, w, radius)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := copyMask(m)
	for i, v := range coverage {
		if v < 1 {
			out.SetGray16(b.Min.X+i%w, b.Min.Y+i/w, color.Gray16{})
		}
	}
	return out, nil
}
