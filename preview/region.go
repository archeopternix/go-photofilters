package preview

import (
	"context"
	"image"
	"image/color"
	"image/draw"
	"math"
)

// rotatedRegion maps cropped output centers to source coordinates. The fitted
// rotation's inscribed frame is centered and has the same parity as the canvas.
type rotatedRegion struct {
	clips  []clip
	kernel *kernel
	tile   *tile
	src    image.RGBA64Image
	rect   image.Rectangle
	transform
}
type clip struct {
	transform
	size image.Point
}

type transform struct {
	x0, y0, cos, sin float64
}

func mapping(b image.Rectangle, size image.Point, crop image.Rectangle, degrees float64) transform {
	s, c := math.Sincos(degrees * math.Pi / 180)
	if math.Mod(degrees, 90) == 0 {
		s, c = math.Round(s), math.Round(c)
	}
	dx, dy := float64(crop.Min.X)-float64(size.X-1)/2, float64(crop.Min.Y)-float64(size.Y-1)/2
	return transform{cos: c, sin: s,
		x0: float64(b.Min.X) + float64(b.Dx()-1)/2 + c*dx + s*dy,
		y0: float64(b.Min.Y) + float64(b.Dy()-1)/2 - s*dx + c*dy}
}
func RotatedRegion(src image.RGBA64Image, size image.Point, crop image.Rectangle, degrees float64) image.RGBA64Image {
	return &rotatedRegion{src: src, rect: image.Rectangle{Max: crop.Size()}, transform: mapping(src.Bounds(), size, crop, degrees)}
}
func (t transform) at(x, y float64) (float64, float64) {
	return t.x0 + t.cos*x + t.sin*y, t.y0 - t.sin*x + t.cos*y
}
func (t transform) compose(next transform) transform {
	x, y := t.at(next.x0, next.y0)
	return transform{x, y, t.cos*next.cos - t.sin*next.sin, t.sin*next.cos + t.cos*next.sin}
}

// Geometry maps output pixels directly to both the unrotated image and
// the calibrated crop where the illumination measurements were taken.
type Geometry struct {
	region  rotatedRegion
	field   *FlatField
	toField transform
}

func NewGeometry(src image.RGBA64Image) Geometry {
	return Geometry{region: rotatedRegion{src: src, rect: image.Rectangle{Max: src.Bounds().Size()}, kernel: lanczos, transform: transform{x0: float64(src.Bounds().Min.X), y0: float64(src.Bounds().Min.Y), cos: 1}}}
}
func (g Geometry) Size() image.Point { return g.region.rect.Size() }
func (g Geometry) Then(size image.Point, crop image.Rectangle, degrees float64) Geometry {
	next := mapping(g.region.rect, size, crop, degrees)
	if len(g.region.clips) > 0 {
		g.region.clips = append([]clip(nil), g.region.clips...)
		for i, c := range g.region.clips {
			g.region.clips[i].transform = c.compose(next)
		}
	}
	if size == g.Size() && math.Mod(degrees, 90) != 0 {
		g.region.clips = append(g.region.clips, clip{next, g.Size()})
	}
	g.region.transform = g.region.compose(next)
	g.region.rect = image.Rectangle{Max: crop.Size()}
	if g.field != nil {
		g.toField = g.toField.compose(next)
	}
	return g
}
func (g Geometry) Calibrated(f *FlatField) Geometry {
	g.field = f
	g.toField = transform{cos: 1}
	return g
}

// Scale the source before rotating a fitted preview. Field coordinates
// still refer to the full-resolution calibration crop.
func (g Geometry) Display(ctx context.Context, size image.Point) (*image.RGBA, error) {
	if size != g.Size() {
		scale := float64(size.X) / float64(g.Size().X)
		b := g.region.src.Bounds()
		reduced := image.Pt(max(1, int(math.Round(float64(b.Dx())*scale))), max(1, int(math.Round(float64(b.Dy())*scale))))
		linear, err := Reduce(ctx, g.region.src, reduced)
		if err != nil {
			return nil, err
		}
		src := image.NewRGBA(image.Rectangle{Max: reduced})
		if err = linear.Render(ctx, src, 0); err != nil {
			return nil, err
		}
		g.region.src = src
		g.region.rect.Max = size
		offset := .5/scale - .5
		x, y := g.region.at(offset, offset)
		g.region.x0 = (x-float64(b.Min.X)+.5)*scale - .5
		g.region.y0 = (y-float64(b.Min.Y)+.5)*scale - .5
		g.toField = g.toField.compose(transform{offset, offset, 1 / scale, 0})
		g.region.clips = append([]clip(nil), g.region.clips...)
		for i, c := range g.region.clips {
			g.region.clips[i].transform = c.compose(transform{offset, offset, 1 / scale, 0})
		}
	}
	img, err := g.Render(ctx)
	if err != nil {
		return nil, err
	}
	out := image.NewRGBA(img.Bounds())
	draw.Draw(out, out.Bounds(), img, image.Point{}, draw.Src)
	return out, nil
}
func (g Geometry) Render(ctx context.Context) (*image.NRGBA64, error) {
	dst := image.NewNRGBA64(g.region.rect)
	size := g.Size()
	err := rows(ctx, (size.Y+block-1)/block, func(strip int) {
		r := g.region
		// Integer mappings require neither interpolation nor temporary pixels.
		if r.kernel != nil && (r.sin != math.Round(r.sin) || r.cos != math.Round(r.cos) || r.x0 != math.Round(r.x0) || r.y0 != math.Round(r.y0)) {
			r.tile = new(tile)
		}
		y0 := strip * block
		for x0 := 0; x0 < size.X; x0 += block {
			if ctx.Err() != nil {
				return
			}
			if r.tile != nil {
				r.tile.load(&r, x0, y0)
			}
			for y := y0; y < min(y0+block, size.Y); y++ {
				for x := x0; x < min(x0+block, size.X); x++ {
					c := r.RGBA64At(x, y)
					p := color.NRGBA64{R: c.R, G: c.G, B: c.B, A: c.A}
					if c.A != 65535 {
						p = color.NRGBA64Model.Convert(c).(color.NRGBA64)
					}
					if g.field != nil {
						fx, fy := g.toField.at(float64(x), float64(y))
						p = g.field.correct(p, fx, fy)
					}
					dst.SetNRGBA64(x, y, p)
				}
			}
		}
	})
	return dst, err
}
func (r *rotatedRegion) Bounds() image.Rectangle { return r.rect }
func (r *rotatedRegion) ColorModel() color.Model { return color.RGBA64Model }
func (r *rotatedRegion) At(x, y int) color.Color { return r.RGBA64At(x, y) }
func (r *rotatedRegion) RGBA64At(x, y int) color.RGBA64 {
	for _, clip := range r.clips {
		u, v := clip.at(float64(x), float64(y))
		if u < -.5 || v < -.5 || u > float64(clip.size.X)-.5 || v > float64(clip.size.Y)-.5 {
			return color.RGBA64{A: 65535}
		}
	}
	sx := r.x0 + r.cos*float64(x) + r.sin*float64(y)
	sy := r.y0 - r.sin*float64(x) + r.cos*float64(y)
	i, j := int(math.Floor(sx)), int(math.Floor(sy))
	if sx == float64(i) && sy == float64(j) {
		if !image.Pt(i, j).In(r.src.Bounds()) {
			return color.RGBA64{A: 65535}
		}
		return r.src.RGBA64At(i, j)
	}
	u, v := float32(sx-float64(i)), float32(sy-float64(j))
	if r.tile != nil {
		return r.sample(i, j, u, v)
	}
	var sum pixel
	b := r.src.Bounds()
	for row, wy := range [2]float32{1 - v, v} {
		for col, wx := range [2]float32{1 - u, u} {
			w := wx * wy
			if !image.Pt(i+col, j+row).In(b) {
				sum.a += w
				continue
			}
			p := r.src.RGBA64At(i+col, j+row)
			if p.A == 0 {
				continue
			}
			if p.A != 65535 {
				w *= float32(p.A) / 65535
				p.R = uint16(uint32(p.R) * 65535 / uint32(p.A))
				p.G = uint16(uint32(p.G) * 65535 / uint32(p.A))
				p.B = uint16(uint32(p.B) * 65535 / uint32(p.A))
			}
			sum.r += w * decode[p.R]
			sum.g += w * decode[p.G]
			sum.b += w * decode[p.B]
			sum.a += w
		}
	}
	if sum.a == 0 {
		return color.RGBA64{}
	}
	channel := func(v float32) uint16 { return uint16(float32(encode16[min(65535, int(v*65535/sum.a+.5))])*sum.a + .5) }
	return color.RGBA64{R: channel(sum.r), G: channel(sum.g), B: channel(sum.b), A: uint16(sum.a*65535 + .5)}
}
