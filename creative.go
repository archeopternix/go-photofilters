package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

// ToneEnds adjusts highlights and shadows progressively toward the endpoints.
type ToneEnds struct{ Whites, Blacks float64 }
type Presence struct{ Clarity, Texture, Dehaze float64 }

// HSL holds hue, saturation and lightness percentages for red through magenta.
type HSL [8][3]int
type NoiseReduction struct {
	Luminance int `json:"luminance"`
	Color     int `json:"color"`
	Detail    int `json:"detail"`
}
type CreativeVignette struct {
	Amount   int `json:"amount"`
	Midpoint int `json:"midpoint"`
}
type Grain float64

// ToneCurve contains six output percentages each for master, red, green and blue.
type ToneCurve [4][6]int

func IdentityCurve() (c ToneCurve) {
	for i := range c {
		c[i] = [6]int{0, 20, 40, 60, 80, 100}
	}
	return
}

// CurveValue interpolates evenly spaced control points in display space.
func CurveValue(points [6]int, x float64) float64 {
	x = unit(x) * 5
	i := min(int(x), 4)
	return (float64(points[i]) + float64(points[i+1]-points[i])*(x-float64(i))) / 100
}

func (c ToneCurve) Validate() error {
	for _, row := range c {
		for _, v := range row {
			if err := field("curve", float64(v), 0, 100); err != nil {
				return err
			}
		}
	}
	return nil
}
func (c ToneCurve) Apply(ctx context.Context, src image.Image) (Result, error) {
	if err := c.Validate(); err != nil {
		return Result{}, err
	}
	d := Diagnostics{Filter: "curve"}
	id := IdentityCurve()
	if c == id {
		return skip(ctx, src, d)
	}
	var lut [3][65536]float64
	for ch := range lut {
		if c[0] == id[0] && c[ch+1] == id[0] {
			continue
		}
		for i := range lut[ch] {
			if i%4096 == 0 && ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			x := CurveValue(c[0], float64(i)/65535)
			lut[ch][i] = decodeSRGB(CurveValue(c[ch+1], x))
		}
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		for i, v := range p {
			if c[0] != id[0] || c[i+1] != id[0] {
				p[i] = lut[i][quantize(encodeInterp(v))]
			}
		}
		return p
	})
}

func (t ToneEnds) Apply(ctx context.Context, src image.Image) (Result, error) {
	if !inRange(t.Whites, -1, 1) || !inRange(t.Blacks, -1, 1) {
		return Result{}, fmt.Errorf("invalid tone endpoints")
	}
	if t == (ToneEnds{}) {
		return skip(ctx, src, Diagnostics{Filter: "tone_ends"})
	}
	return mapPixels(ctx, src, Diagnostics{Filter: "tone_ends"}, func(_, _ int, p rgb) rgb {
		l := encodeInterp(p.luminance())
		return p.withLuminance(decodeSRGB(unit(l+.25*(t.Whites*l*l*l+t.Blacks*(1-l)*(1-l)*(1-l)))), ProtectGamut)
	})
}

func (h HSL) Validate() error {
	for _, band := range h {
		for _, v := range band {
			if err := field("HSL", float64(v), -100, 100); err != nil {
				return err
			}
		}
	}
	return nil
}
func (h HSL) Apply(ctx context.Context, src image.Image) (Result, error) {
	if err := h.Validate(); err != nil {
		return Result{}, err
	}
	return mapPixels(ctx, src, Diagnostics{Filter: "hsl"}, func(_, _ int, p rgb) rgb {
		q := rgb{encodeInterp(p[0]), encodeInterp(p[1]), encodeInterp(p[2])}
		hi, lo := q.high(), q.low()
		delta := hi - lo
		if delta == 0 {
			return p
		}
		var hue float64
		switch hi {
		case q[0]:
			hue = (q[1] - q[2]) / delta
		case q[1]:
			hue = 2 + (q[2]-q[0])/delta
		default:
			hue = 4 + (q[0]-q[1])/delta
		}
		if hue < 0 {
			hue += 6
		}
		centers := [...]float64{0, .5, 1, 2, 3, 4, 4.5, 5, 6}
		i := 0
		for i < 7 && hue >= centers[i+1] {
			i++
		}
		w := (hue - centers[i]) / (centers[i+1] - centers[i])
		mix := func(k int) float64 { return ((1-w)*float64(h[i][k]) + w*float64(h[(i+1)%8][k])) / 100 }
		dh, ds, dl := mix(0), mix(1), mix(2)
		if dh == 0 && ds == 0 && dl == 0 {
			return p
		}
		light := (hi + lo) / 2
		sat := unit(delta / (1 - math.Abs(2*light-1)) * (1 + ds))
		light = unit(light + .5*dl*delta)
		hue = math.Mod(hue+6+dh, 6)
		chroma := (1 - math.Abs(2*light-1)) * sat
		for k, offset := range [...]float64{0, 4, 2} {
			a := math.Mod(hue+offset, 6)
			p[k] = decodeSRGB(light + chroma*(unit(math.Abs(a-3)-1)-.5))
		}
		return p
	})
}

func (v CreativeVignette) Validate() error {
	if err := field("midpoint", float64(v.Midpoint), 0, 100); err != nil {
		return err
	}
	return field("amount", float64(v.Amount), -100, 100)
}
func (v CreativeVignette) Apply(ctx context.Context, src image.Image) (Result, error) {
	if err := v.Validate(); err != nil {
		return Result{}, err
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	start := float64(v.Midpoint) * .008
	return mapPixels(ctx, src, Diagnostics{Filter: "creative_vignette"}, func(x, y int, p rgb) rgb {
		dx := float64(2*(x-b.Min.X)+1)/float64(b.Dx()) - 1
		dy := float64(2*(y-b.Min.Y)+1)/float64(b.Dy()) - 1
		r := unit((math.Sqrt((dx*dx+dy*dy)/2) - start) / (1 - start))
		amount := float64(v.Amount) * .01 * r * r * (3 - 2*r)
		for i, a := range p {
			p[i] = a*(1-math.Abs(amount)) + max(0, amount)
		}
		return p
	})
}
func (g Grain) Apply(ctx context.Context, src image.Image) (Result, error) {
	if err := field("grain", float64(g), 0, 1); err != nil {
		return Result{}, err
	}
	if g == 0 {
		return skip(ctx, src, Diagnostics{Filter: "grain"})
	}
	return mapPixels(ctx, src, Diagnostics{Filter: "grain"}, func(x, y int, p rgb) rgb {
		// Coordinate hash keeps repeated renders stable.
		n := uint32(x)*0x9e3779b9 + uint32(y)*0x85ebca6b
		n = (n ^ (n >> 16)) * 0x7feb352d
		n = (n ^ (n >> 15)) * 0x846ca68b
		d := (float64(n^(n>>16))/4294967295 - .5) * .16 * float64(g)
		for i, a := range p {
			p[i] = decodeSRGB(unit(encodeInterp(a) + d))
		}
		return p
	})
}

// neighborhood averages nearby pixels, weighting by alpha and optionally
// suppressing contributions across luminance edges.
func neighborhood(src image.Image, b image.Rectangle, x, y, r int, p rgb, edge float64) rgb {
	out := p
	total := 1.
	for j := -r; j <= r; j += r {
		for i := -r; i <= r; i += r {
			if i == 0 && j == 0 || !image.Pt(x+i, y+j).In(b) {
				continue
			}
			c := straightAt(src, x+i, y+j)
			q := linear(c).rgb
			diff := (q.luminance() - p.luminance()) * edge
			w := float64(c.A) / 65535 / (1 + diff*diff)
			for k := range out {
				out[k] += w * q[k]
			}
			total += w
		}
	}
	for k := range out {
		out[k] /= total
	}
	return out
}
func (a Presence) Apply(ctx context.Context, src image.Image) (Result, error) {
	for _, v := range []float64{a.Clarity, a.Texture, a.Dehaze} {
		if err := field("presence", v, -1, 1); err != nil {
			return Result{}, err
		}
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	r := max(2, min(b.Dx(), b.Dy())/160)
	return mapPixels(ctx, src, Diagnostics{Filter: "presence"}, func(x, y int, p rgb) rgb {
		l := p.luminance()
		target := l
		if a.Texture != 0 {
			target += a.Texture * (l - neighborhood(src, b, x, y, 1, p, 0).luminance())
		}
		if a.Clarity != 0 {
			target += a.Clarity * (l - neighborhood(src, b, x, y, r, p, 4).luminance())
		}
		if a.Dehaze != 0 {
			// Estimate veiling light from the local dark channel.
			veil := .65 * a.Dehaze * min(p.low(), neighborhood(src, b, x, y, r, p, 0).low())
			for k, v := range p {
				p[k] = unit((v - veil) / (1 - veil))
			}
			target += p.luminance() - l
		}
		return p.withLuminance(unit(target), ProtectGamut)
	})
}
func (n NoiseReduction) Validate() error {
	for _, v := range []int{n.Luminance, n.Color, n.Detail} {
		if err := field("noise reduction", float64(v), 0, 100); err != nil {
			return err
		}
	}
	return nil
}
func (n NoiseReduction) Apply(ctx context.Context, src image.Image) (Result, error) {
	if err := n.Validate(); err != nil {
		return Result{}, err
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	return mapPixels(ctx, src, Diagnostics{Filter: "noise"}, func(x, y int, p rgb) rgb {
		q := neighborhood(src, b, x, y, 1, p, 4+float64(n.Detail)*.75)
		dl := q.luminance() - p.luminance()
		for i, v := range p {
			p[i] = unit(v + .01*(float64(n.Luminance)*dl+float64(n.Color)*(q[i]-v-dl)))
		}
		return p
	})
}
