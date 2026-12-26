// Package preview prepares immutable linear-light images and display buffers.
package preview

import (
	"context"
	"image"
	"image/color"
	"math"
	"runtime"
	"sync"

	"golang.org/x/image/draw"
)

// Fit prepares a display raster in parallel so the UI only copies pixels at
// fit zoom. All stripes use the same transform, including at their boundaries.
func Fit(ctx context.Context, src, dst *image.RGBA) error {
	b := dst.Bounds()
	const stripe = 64
	return rows(ctx, (b.Dy()+stripe-1)/stripe, func(i int) {
		r := image.Rect(0, i*stripe, b.Dx(), min(b.Dy(), (i+1)*stripe))
		draw.ApproxBiLinear.Scale(dst.SubImage(r).(*image.RGBA), b, src, src.Bounds(), draw.Src, nil)
	})
}

// Pixels are premultiplied linear sRGB. Keeping alpha separate from exposure
// preserves transparent PNG edges when reducing a source.
type pixel struct{ r, g, b, a float32 }
type Image struct {
	Size   image.Point
	pixels []pixel
}

var decode [65536]float32
var encode [65536]byte
var encode16 [65536]uint16

func init() {
	for i := range decode {
		v := float64(i) / 65535
		linear := v / 12.92
		if v > .04045 {
			linear = math.Pow((v+.055)/1.055, 2.4)
		}
		decode[i] = float32(linear)
		srgb := 12.92 * v
		if v > .0031308 {
			srgb = 1.055*math.Pow(v, 1/2.4) - .055
		}
		encode[i] = byte(math.Round(255 * srgb))
		encode16[i] = uint16(math.Round(65535 * srgb))
	}
}

func rows(ctx context.Context, height int, fn func(int)) error {
	var group sync.WaitGroup
	n := min(runtime.GOMAXPROCS(0), 8, height)
	for i := range n {
		group.Add(1)
		go func() {
			defer group.Done()
			for y := height * i / n; y < height*(i+1)/n && ctx.Err() == nil; y++ {
				fn(y)
			}
		}()
	}
	group.Wait()
	return ctx.Err()
}

func Linearize(ctx context.Context, src image.Image) (*Image, error) {
	return Reduce(ctx, src, src.Bounds().Size())
}

// Reduce averages source cells in premultiplied linear RGB without
// allocating a full-size float buffer for a canvas-sized preview.
func Reduce(ctx context.Context, src image.Image, size image.Point) (*Image, error) {
	b := src.Bounds()
	w, h := size.X, size.Y
	out := &Image{size, make([]pixel, w*h)}
	var at func(int, int) color.RGBA64
	if s, ok := src.(image.RGBA64Image); ok {
		at = s.RGBA64At
	} else {
		at = func(x, y int) color.RGBA64 { return color.RGBA64Model.Convert(src.At(x, y)).(color.RGBA64) }
	}
	err := rows(ctx, h, func(y int) {
		y0, y1 := y*b.Dy()/h, (y+1)*b.Dy()/h
		for x := range w {
			x0, x1 := x*b.Dx()/w, (x+1)*b.Dx()/w
			var sum pixel
			for j := y0; j < y1; j++ {
				for i := x0; i < x1; i++ {
					c := at(i+b.Min.X, j+b.Min.Y)
					if c.A == 65535 {
						sum.r += decode[c.R]
						sum.g += decode[c.G]
						sum.b += decode[c.B]
						sum.a++
					} else if c.A != 0 {
						a := float32(c.A) / 65535
						channel := func(v uint16) float32 { return a * decode[min(65535, uint32(v)*65535/uint32(c.A))] }
						sum.r += channel(c.R)
						sum.g += channel(c.G)
						sum.b += channel(c.B)
						sum.a += a
					}
				}
			}
			f := 1 / float32((x1-x0)*(y1-y0))
			out.pixels[y*w+x] = pixel{sum.r * f, sum.g * f, sum.b * f, sum.a * f}
		}
	})
	return out, err
}

func (src *Image) Render(ctx context.Context, dst *image.RGBA, ev float32) error {
	gain := float32(math.Exp2(float64(ev))) * 65535
	return rows(ctx, src.Size.Y, func(y int) {
		row := dst.Pix[y*dst.Stride:]
		for x, p := range src.pixels[y*src.Size.X : (y+1)*src.Size.X] {
			d := row[4*x : 4*x+4]
			if p.a == 1 {
				d[0] = encode[min(65535, int(p.r*gain+.5))]
				d[1] = encode[min(65535, int(p.g*gain+.5))]
				d[2] = encode[min(65535, int(p.b*gain+.5))]
				d[3] = 255
			} else if p.a == 0 {
				clear(d)
			} else {
				channel := func(v float32) byte { return byte(float32(encode[min(65535, int(v*gain/p.a+.5))])*p.a + .5) }
				d[0], d[1], d[2], d[3] = channel(p.r), channel(p.g), channel(p.b), byte(p.a*255+.5)
			}
		}
	})
}

// Sample averages an opaque 5x5 patch in linear RGB.
func (src *Image) Sample(p image.Point) ([3]float64, bool) {
	var rgb [3]float64
	var count float64
	r := image.Rect(p.X-2, p.Y-2, p.X+3, p.Y+3).Intersect(image.Rectangle{Max: src.Size})
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			v := src.pixels[y*src.Size.X+x]
			if v.a != 1 {
				continue
			}
			rgb[0] += float64(v.r)
			rgb[1] += float64(v.g)
			rgb[2] += float64(v.b)
			count++
		}
	}
	if count == 0 {
		return rgb, false
	}
	for i := range rgb {
		rgb[i] /= count
	}
	return rgb, min(rgb[0], rgb[1], rgb[2]) > .0001 && max(rgb[0], rgb[1], rgb[2]) < .995
}
