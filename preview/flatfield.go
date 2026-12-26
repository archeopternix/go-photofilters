package preview

import (
	"context"
	"errors"
	"image"
	"image/color"
	"math"
	"slices"
)

// FlatField retains a small grid of linear RGB gains, independent of display zoom.
type FlatField struct {
	Size               image.Point
	Grid               image.Point
	Gains              []float32
	Balance            [3]float32
	PreserveBrightness bool
}

type Correction struct {
	Illumination, Color float32
	PreserveBrightness  bool
}

func DefaultCorrection() Correction {
	return Correction{Illumination: 1, Color: .3, PreserveBrightness: true}
}

var projectionGamma [65536]float32

func init() {
	for i := range projectionGamma {
		projectionGamma[i] = float32(math.Pow(float64(i)/65535, 1/1.2))
	}
}

func luminance(r, g, b float32) float32 { return .2126*r + .7152*g + .0722*b }

func NewFlatField(ctx context.Context, src image.Image, correction Correction) (*FlatField, error) {
	if !(correction.Illumination >= 0 && correction.Illumination <= 1 && correction.Color >= 0 && correction.Color <= 1) {
		return nil, errors.New("calibration strengths must be between zero and one")
	}
	b := src.Bounds()
	if min(b.Dx(), b.Dy()) < 16 {
		return nil, errors.New("reference crop is too small")
	}
	grid := image.Pt(min(64, b.Dx()/8), min(64, b.Dy()/8))
	cells := make([]pixel, grid.X*grid.Y)
	var valid, clipped int
	raster, ok := src.(image.RGBA64Image)
	if !ok {
		return nil, errors.New("reference requires a developed RGB image")
	}
	// Stratify the samples so each grid cell contributes equally.
	width, height := 8*grid.X, 8*grid.Y
	for y := 0; y < height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < width; x++ {
			c := raster.RGBA64At(b.Min.X+(2*x+1)*b.Dx()/(2*width), b.Min.Y+(2*y+1)*b.Dy()/(2*height))
			r, g, blue := c.R, c.G, c.B
			if c.A != 65535 {
				continue
			}
			if max(r, g, blue) >= 65400 {
				clipped++
				continue
			}
			if min(r, g, blue) < 4096 {
				continue
			}
			p := &cells[(y/8)*grid.X+x/8]
			p.r += decode[r]
			p.g += decode[g]
			p.b += decode[blue]
			p.a++
			valid++
		}
	}
	total := width * height
	if clipped > total/5 {
		return nil, errors.New("white reference is overexposed. Reduce exposure and try again")
	}
	if valid < total*2/3 {
		return nil, errors.New("too little usable white area. Check the crop and exposure")
	}
	var levels []float32
	var white pixel
	for _, p := range cells {
		if p.a > 0 {
			levels = append(levels, luminance(p.r, p.g, p.b)/p.a)
			white.r += p.r
			white.g += p.g
			white.b += p.b
		}
	}
	slices.Sort(levels)
	target := levels[len(levels)/2]
	if target < .08 {
		return nil, errors.New("white reference is too dark")
	}
	f := &FlatField{Size: b.Size(), Grid: grid, Gains: make([]float32, len(cells)), PreserveBrightness: correction.PreserveBrightness}
	// Interpolate white balance in stops, independently of local shading.
	yWhite := luminance(white.r, white.g, white.b)
	for c, v := range [3]float32{white.r, white.g, white.b} {
		f.Balance[c] = float32(math.Pow(float64(min(2, max(.5, yWhite/v))), float64(correction.Color)))
	}
	// Smooth neighboring cells with a separable 1:2:1 kernel. Empty regions
	// without any nearby measurements retain unity gain.
	for i := range cells {
		x, y := i%grid.X, i/grid.X
		var sum pixel
		for j := max(0, y-1); j <= min(grid.Y-1, y+1); j++ {
			for k := max(0, x-1); k <= min(grid.X-1, x+1); k++ {
				p := cells[j*grid.X+k]
				w := float32(1)
				if j == y {
					w *= 2
				}
				if k == x {
					w *= 2
				}
				sum.r += w * p.r
				sum.g += w * p.g
				sum.b += w * p.b
				sum.a += w * p.a
			}
		}
		f.Gains[i] = 1
		if sum.a > 0 {
			gain := min(1.5, max(.75, target*sum.a/luminance(sum.r, sum.g, sum.b)))
			f.Gains[i] += correction.Illumination * (gain - 1)
		}
	}
	return f, ctx.Err()
}

func gridPosition(pos float64, size, n int) (int, float32) {
	u := min(float32(n-1), max(0, (float32(pos)+.5)*float32(n)/float32(size)-.5))
	i := min(n-2, int(u))
	return i, u - float32(i)
}

func (f *FlatField) Apply(ctx context.Context, src image.Image) (*image.NRGBA64, error) {
	b := src.Bounds()
	if b.Size() != f.Size {
		return nil, errors.New("reference and image geometry differ")
	}
	dst := image.NewNRGBA64(image.Rectangle{Max: b.Size()})
	err := rows(ctx, b.Dy(), func(y int) {
		for x := 0; x < b.Dx(); x++ {
			p := color.NRGBA64Model.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA64)
			dst.SetNRGBA64(x, y, f.correct(p, float64(x), float64(y)))
		}
	})
	return dst, err
}

func (f *FlatField) correct(p color.NRGBA64, fx, fy float64) color.NRGBA64 {
	n := f.Grid.X
	if fx < -.5 || fy < -.5 || fx > float64(f.Size.X)-.5 || fy > float64(f.Size.Y)-.5 {
		return color.NRGBA64{A: 65535}
	}
	j, v := gridPosition(fy, f.Size.Y, f.Grid.Y)
	i, u := gridPosition(fx, f.Size.X, n)
	cell := f.Gains[j*n+i:]
	if p.A != 0 {
		top := cell[0] + u*(cell[1]-cell[0])
		bottom := cell[n] + u*(cell[n+1]-cell[n])
		gain := top + v*(bottom-top)
		r, g, b := decode[p.R], decode[p.G], decode[p.B]
		rgb := [3]float32{r * f.Balance[0], g * f.Balance[1], b * f.Balance[2]}
		l := luminance(rgb[0], rgb[1], rgb[2])
		if l > 0 {
			target := l
			if f.PreserveBrightness {
				target = luminance(r, g, b)
			}
			gain = projectionGamma[min(65535, int(target*gain*65535+.5))] / l
			// Limit saturation expansion before a channel crosses black.
			chroma := float32(1.1)
			if low := min(rgb[0], rgb[1], rgb[2]); low < l/10 {
				chroma = min(chroma, l/(l-low))
			}
			for i, v := range rgb {
				rgb[i] = max(0, l+(v-l)*chroma)
			}
		}
		// Compress overflowing highlights uniformly to retain their hue.
		scale := 65535 * gain / max(1, gain*max(rgb[0], rgb[1], rgb[2]))
		for c, a := range []*uint16{&p.R, &p.G, &p.B} {
			*a = encode16[min(65535, int(rgb[c]*scale+.5))]
		}
	}
	return p
}
