package filters

import (
	"context"
	"image"
	"math"
)

type Noise struct {
	luma, chroma float64
	known        bool
}

// Sample native adjacent pixels, rejecting edges before taking the
// median absolute residual from the four-neighbor mean.
func MeasureNoise(ctx context.Context, src image.Image) Noise {
	b := src.Bounds().Inset(1)
	step := max(1, max(b.Dx(), b.Dy())/192)
	var luma, chroma []float64
	for y := b.Min.Y; y < b.Max.Y; y += step {
		if ctx.Err() != nil {
			return Noise{}
		}
		for x := b.Min.X; x < b.Max.X; x += step {
			p := decode(straightAt(src, x, y))
			if p.alpha == 0 || p.y < .03 || p.y > .85 {
				continue
			}
			var dy, dr, db, edge float64
			for _, q := range [...]image.Point{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				n := decode(straightAt(src, x+q.X, y+q.Y))
				if n.alpha == 0 {
					edge = 1
					break
				}
				edge = max(edge, math.Abs(p.y-n.y))
				dy += p.y - n.y
				dr += p.r - n.r
				db += p.b - n.b
			}
			if edge < .055 {
				luma = append(luma, math.Abs(dy)/4)
				chroma = append(chroma, math.Hypot(dr-dy, db-dy)/4)
			}
		}
	}
	if len(luma) < 64 {
		return Noise{}
	}
	return Noise{1.326 * upperMedian(luma), upperMedian(chroma), true}
}
func (n Noise) Denoise() ChromaDenoise {
	return ChromaDenoise{Amount: .75 * unit((n.chroma-.003)/.025), Radius: 2, RangeSigma: max(.012, 2.5*n.luma)}
}

type rows struct {
	b            image.Rectangle
	data         [][]pixel
	next, radius int
	spatial      [11]float64
}

func newRows(b image.Rectangle, r int) *rows {
	w := &rows{b: b, next: b.Min.Y, radius: r, data: make([][]pixel, 2*r+1)}
	for i := range w.data {
		w.data[i] = make([]pixel, b.Dx())
		w.spatial[i] = math.Exp(-2 * float64((i-r)*(i-r)) / float64(r*r))
	}
	return w
}
func (w *rows) row(y int) []pixel { return w.data[(y-w.b.Min.Y)%len(w.data)] }
func (w *rows) load(src image.Image, y int) {
	for w.next <= y+w.radius && w.next < w.b.Max.Y {
		row := w.row(w.next)
		for i := range row {
			row[i] = decode(straightAt(src, w.b.Min.X+i, w.next))
		}
		w.next++
	}
}
func (w *rows) smooth(x, y int, p pixel, s ChromaDenoise) (float64, float64, float64) {
	var r, b, sum float64
	radius := w.radius
	for j := max(y-radius, w.b.Min.Y); j <= min(y+radius, w.b.Max.Y-1); j++ {
		row := w.row(j)
		for i := max(x-radius, w.b.Min.X); i <= min(x+radius, w.b.Max.X-1); i++ {
			q := row[i-w.b.Min.X]
			d := (q.y - p.y) / s.RangeSigma
			weight := float64(q.alpha) * w.spatial[j-y+radius] * w.spatial[i-x+radius] * math.Exp(-.5*d*d)
			sum += weight
			r += weight * (q.r - q.y)
			b += weight * (q.b - q.y)
		}
	}
	if sum == 0 {
		return p.r, p.g, p.b
	}
	return atY(p.y, (1-s.Amount)*(p.r-p.y)+s.Amount*r/sum, (1-s.Amount)*(p.b-p.y)+s.Amount*b/sum)
}
