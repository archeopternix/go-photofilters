package filters

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"

	"gonum.org/v1/gonum/stat"
)

const defaultSampleEdge = 512
const maxSampleEdge = 1024

// AnalysisOptions selects a source rectangle and maximum sampled edge in pixels.
type AnalysisOptions struct {
	MaxEdge int
	Region  image.Rectangle
}

// ClippingCounts counts sampled pixels with a channel at a black or white endpoint.
type ClippingCounts struct{ Black, White int }

// Analysis reports linear-light statistics over alpha-weighted area samples.
// Each histogram has 256 uniformly spaced bins. Completely transparent cells are excluded.
type Analysis struct {
	Region                     image.Rectangle
	SampleSize                 image.Point
	ValidSamples               int
	Luminance                  [256]int
	Channels                   [3][256]int
	Clipping                   ClippingCounts
	P01, P05, Median, P95, P99 float64
}

// DefaultAnalysisOptions uses a maximum sampled edge of 512 pixels over the full image.
func DefaultAnalysisOptions() AnalysisOptions { return AnalysisOptions{MaxEdge: defaultSampleEdge} }

// Analyze measures linear Rec.709 luminance and RGB without modifying the source.
func Analyze(ctx context.Context, src image.Image, opts ...AnalysisOptions) (Analysis, error) {
	c, err := configValue("Analyze", DefaultAnalysisOptions(), opts)
	if err != nil {
		return Analysis{}, err
	}
	s, err := sampleImage(ctx, src, c.Region, c.MaxEdge)
	if err != nil {
		return Analysis{}, err
	}
	a := Analysis{Region: s.region, SampleSize: image.Pt(s.width, s.height)}
	ls := make([]float64, 0, len(s.pixels))
	for i, p := range s.pixels {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return Analysis{}, err
			}
		}
		if p.alpha == 0 {
			continue
		}
		y := p.luminance()
		ls = append(ls, y)
		a.Luminance[min(255, int(256*unit(y)))]++
		for j, v := range p.rgb {
			a.Channels[j][min(255, int(256*unit(v)))]++
		}
		if p.low() <= 1e-12 {
			a.Clipping.Black++
		}
		if p.high() >= 1-1e-12 {
			a.Clipping.White++
		}
	}
	a.ValidSamples = len(ls)
	if len(ls) > 0 {
		slices.Sort(ls)
		a.P01, a.P05, a.Median, a.P95, a.P99 = quantile(.01, ls), quantile(.05, ls), quantile(.5, ls), quantile(.95, ls), quantile(.99, ls)
	}
	if err := ctx.Err(); err != nil {
		return Analysis{}, err
	}
	return a, nil
}

type sampledImage struct {
	region, source image.Rectangle
	width, height  int
	pixels         []linearPixel
}

func sampleEdge(edge int) error {
	if edge < 1 || edge > maxSampleEdge {
		return fmt.Errorf("sample edge must be between 1 and %d", maxSampleEdge)
	}
	return nil
}

func sampleImage(ctx context.Context, src image.Image, region image.Rectangle, edge int) (sampledImage, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return sampledImage{}, err
	}
	if err := sampleEdge(edge); err != nil {
		return sampledImage{}, err
	}
	r, err := regionWithin(b, region)
	if err != nil {
		return sampledImage{}, err
	}
	scale := min(1, float64(edge)/float64(max(r.Dx(), r.Dy())))
	w, h := max(1, int(math.Round(float64(r.Dx())*scale))), max(1, int(math.Round(float64(r.Dy())*scale)))
	s := sampledImage{region: r, source: b, width: w, height: h, pixels: make([]linearPixel, w*h)}
	sx, sy := float64(r.Dx())/float64(w), float64(r.Dy())/float64(h)
	visited := 0
	for y := range h {
		top, bottom := float64(y)*sy, min(float64(r.Dy()), float64(y+1)*sy)
		for x := range w {
			left, right := float64(x)*sx, min(float64(r.Dx()), float64(x+1)*sx)
			var sum linearPixel
			for j := int(top); j < int(math.Ceil(bottom)); j++ {
				wy := min(bottom, float64(j+1)) - max(top, float64(j))
				for i := int(left); i < int(math.Ceil(right)); i++ {
					if visited&1023 == 0 {
						if err := ctx.Err(); err != nil {
							return sampledImage{}, err
						}
					}
					visited++
					weight := wy * (min(right, float64(i+1)) - max(left, float64(i)))
					p := linear(straightAt(src, r.Min.X+i, r.Min.Y+j))
					weight *= p.alpha
					sum.alpha += weight
					for c, v := range p.rgb {
						sum.rgb[c] += v * weight
					}
				}
			}
			if sum.alpha > 0 {
				for c := range sum.rgb {
					sum.rgb[c] /= sum.alpha
				}
				sum.alpha = unit(sum.alpha / ((right - left) * (bottom - top)))
			}
			s.pixels[y*w+x] = sum
		}
	}
	if err := ctx.Err(); err != nil {
		return sampledImage{}, err
	}
	return s, nil
}

func quantile(q float64, sorted []float64) float64 {
	return stat.Quantile(q, stat.LinInterp, sorted, nil)
}

func median(values []float64) float64 {
	slices.Sort(values)
	return quantile(.5, values)
}

func sampledLuminance(ctx context.Context, src image.Image) ([]float64, error) {
	s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
	if err != nil {
		return nil, err
	}
	values := make([]float64, 0, len(s.pixels))
	for _, p := range s.pixels {
		y := p.luminance()
		if p.alpha >= .5 && y > .002 && p.high() < .998 {
			values = append(values, y)
		}
	}
	slices.Sort(values)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return values, nil
}
