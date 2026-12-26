package preview

import (
	"image"
	"image/color"
	"math"
)

const phases = 1024

type kernel [phases + 1][6]float32

var lanczos = weights(3)

func weights(radius int) *kernel {
	k := new(kernel)
	sinc := func(x float64) float64 {
		if x == 0 {
			return 1
		}
		return math.Sin(math.Pi*x) / (math.Pi * x)
	}
	for i := range k {
		var sum float32
		for j := range k[i] {
			x := math.Abs(float64(j-2) - float64(i)/phases)
			if x >= float64(radius) {
				continue
			}
			v := sinc(x) * sinc(x/3)
			if radius == 2 {
				if x < 1 {
					v = 1 + x*x*(1.5*x-2.5)
				} else {
					v = 2 + x*(-4+x*(2.5-.5*x))
				}
			}
			k[i][j] = float32(v)
			sum += float32(v)
		}
		for j := range k[i] {
			k[i][j] /= sum
		}
	}
	return k
}

// A 32-pixel square spans at most 45 source pixels when rotated.
// Leave space for the six-tap filter and fractional offsets.
const block = 32
const stride = 52

type tile struct {
	x, y int
	data [stride * stride]pixel
}

func (t *tile) load(r *rotatedRegion, x, y int) {
	cx, cy := r.at(float64(x)+15.5, float64(y)+15.5)
	t.x, t.y = int(math.Floor(cx))-25, int(math.Floor(cy))-25
	b := r.src.Bounds()
	for row := range stride {
		for col := range stride {
			x, y := t.x+col, t.y+row
			c := color.RGBA64{A: 65535}
			if image.Pt(x, y).In(b) {
				c = r.src.RGBA64At(x, y)
			}
			p := pixel{decode[c.R], decode[c.G], decode[c.B], 1}
			if c.A != 65535 {
				if c.A == 0 {
					p = pixel{}
				} else {
					a := float32(c.A) / 65535
					p = pixel{a * decode[uint32(c.R)*65535/uint32(c.A)], a * decode[uint32(c.G)*65535/uint32(c.A)], a * decode[uint32(c.B)*65535/uint32(c.A)], a}
				}
			}
			t.data[row*stride+col] = p
		}
	}
}

// Bound the negative lobes by the central four samples to suppress ringing.
func (r *rotatedRegion) sample(i, j int, u, v float32) color.RGBA64 {
	wx, wy := &r.kernel[int(u*phases+.5)], &r.kernel[int(v*phases+.5)]
	var sum, hi pixel
	lo := pixel{1, 1, 1, 1}
	t := r.tile
	start := (j-t.y-2)*stride + i - t.x - 2
	for row, fy := range wy {
		if fy == 0 && row != 2 && row != 3 {
			continue
		}
		for col, fx := range wx {
			if fx == 0 && col != 2 && col != 3 {
				continue
			}
			p := t.data[start+row*stride+col]
			w := fx * fy
			sum.r += p.r * w
			sum.g += p.g * w
			sum.b += p.b * w
			sum.a += p.a * w
			if (row == 2 || row == 3) && (col == 2 || col == 3) {
				lo.r = min(lo.r, p.r)
				lo.g = min(lo.g, p.g)
				lo.b = min(lo.b, p.b)
				lo.a = min(lo.a, p.a)
				hi.r = max(hi.r, p.r)
				hi.g = max(hi.g, p.g)
				hi.b = max(hi.b, p.b)
				hi.a = max(hi.a, p.a)
			}
		}
	}
	a := min(hi.a, max(lo.a, sum.a))
	if a <= 0 {
		return color.RGBA64{}
	}
	channel := func(x, l, h float32) uint16 {
		return uint16(float32(encode16[min(65535, int(min(h, max(l, x))*65535/a+.5))])*a + .5)
	}
	return color.RGBA64{R: channel(sum.r, lo.r, hi.r), G: channel(sum.g, lo.g, hi.g), B: channel(sum.b, lo.b, hi.b), A: uint16(a*65535 + .5)}
}
