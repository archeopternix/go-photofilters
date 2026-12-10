package filters

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"

	"github.com/gohugoio/gift"
)

// FlatFieldVignette builds an RGB gain grid from a uniformly illuminated reference.
// Apply it to images with the same crop and orientation as the reference.
func FlatFieldVignette(ctx context.Context, reference image.Image, values ...VignetteEstimateOptions) (VignetteProfile, error) {
	o, err := configValue("FlatFieldVignette", DefaultVignetteEstimateOptions(), values)
	if err != nil {
		return VignetteProfile{}, err
	}
	if err := validateVignetteOptions(o); err != nil {
		return VignetteProfile{}, err
	}
	s, err := sampleImage(ctx, reference, image.Rectangle{}, min(o.SampleSize, 64))
	if err != nil {
		return VignetteProfile{}, err
	}
	region, err := regionWithin(s.source, o.AnalysisRegion)
	if err != nil {
		return VignetteProfile{}, err
	}
	grid := &GainGrid{Width: s.width, Height: s.height, Values: make([][3]float64, len(s.pixels))}
	valid := make([]bool, len(s.pixels))
	invalid := 0
	for i, p := range s.pixels {
		x, y := i%s.width, i/s.width
		sx := s.source.Min.X + min(s.source.Dx()-1, int((float64(x)+.5)*float64(s.source.Dx())/float64(s.width)))
		sy := s.source.Min.Y + min(s.source.Dy()-1, int((float64(y)+.5)*float64(s.source.Dy())/float64(s.height)))
		valid[i] = p.alpha >= .95 && p.low() > .005 && p.high() < .985 && image.Pt(sx, sy).In(region)
		if !valid[i] {
			invalid++
		}
	}
	if invalid*10 > len(valid) {
		return VignetteProfile{}, fmt.Errorf("flat-field reference has too many dark, clipped, transparent, or excluded cells")
	}
	raw := image.NewNRGBA64(image.Rect(0, 0, s.width, s.height))
	for y := range s.height {
		if err := ctx.Err(); err != nil {
			return VignetteProfile{}, err
		}
		for x := range s.width {
			i := y*s.width + x
			p := s.pixels[i].rgb
			if !valid[i] {
				var count, neighbors int
				p = rgb{}
				for py := max(0, y-1); py <= min(s.height-1, y+1); py++ {
					for px := max(0, x-1); px <= min(s.width-1, x+1); px++ {
						j := py*s.width + px
						if j == i {
							continue
						}
						neighbors++
						if !valid[j] {
							continue
						}
						count++
						for k, v := range s.pixels[j].rgb {
							p[k] += v
						}
					}
				}
				if count == 0 || count*4 < neighbors*3 {
					return VignetteProfile{}, fmt.Errorf("flat-field reference contains a gap around grid cell (%d,%d)", x, y)
				}
				for k := range p {
					p[k] /= float64(count)
				}
			}
			raw.SetNRGBA64(x, y, color.NRGBA64{R: quantize(p[0]), G: quantize(p[1]), B: quantize(p[2]), A: 65535})
		}
	}
	// GIFT receives opaque linear-light samples, with explicit 16-bit storage at each pass.
	for _, op := range []gift.Filter{gift.Median(3, false), gift.GaussianBlur(.8)} {
		if err := ctx.Err(); err != nil {
			return VignetteProfile{}, err
		}
		filter := gift.NewWithOptions(gift.Options{Workers: 1}, op)
		out := image.NewNRGBA64(filter.Bounds(raw.Bounds()))
		if err := filter.Draw(out, raw); err != nil {
			return VignetteProfile{}, fmt.Errorf("smooth flat-field reference: %w", err)
		}
		raw = out
	}
	var center [3][]float64
	for y := s.height / 3; y < s.height-s.height/3; y++ {
		for x := s.width / 3; x < s.width-s.width/3; x++ {
			p := raw.NRGBA64At(x, y)
			for i, v := range [3]uint16{p.R, p.G, p.B} {
				center[i] = append(center[i], float64(v))
			}
		}
	}
	central := rgb{median(center[0]), median(center[1]), median(center[2])}
	for y := range s.height {
		for x := range s.width {
			p := raw.NRGBA64At(x, y)
			if min(p.R, p.G, p.B) == 0 {
				return VignetteProfile{}, fmt.Errorf("flat-field smoothing produced a zero channel")
			}
			grid.Values[y*s.width+x] = [3]float64{
				min(o.MaxGain, central[0]/float64(p.R)), min(o.MaxGain, central[1]/float64(p.G)), min(o.MaxGain, central[2]/float64(p.B)),
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return VignetteProfile{}, err
	}
	p := DefaultVignetteProfile()
	p.Grid, p.MaxGain = grid, o.MaxGain
	return p, nil
}

const gradientBuckets = 129

type gradientHistogram [gradientBuckets]uint64

func (h *gradientHistogram) add(v float64) {
	i := int(math.Round((clamp(v, -4, 4) + 4) * (gradientBuckets - 1) / 8))
	h[i]++
}

func (h *gradientHistogram) quantile(q float64, n int) float64 {
	target := uint64(math.Round(q * float64(n-1)))
	var sum uint64
	for i, v := range h {
		sum += v
		if sum > target {
			return 8*float64(i)/(gradientBuckets-1) - 4
		}
	}
	return 0
}

type batchBin struct {
	gx, gy gradientHistogram
	u, v   float64
	count  int
}

// VignetteCalibrator accumulates bounded optical statistics. Call it sequentially.
// Use NewVignetteCalibrator to set its options.
type VignetteCalibrator struct {
	options                          VignetteEstimateOptions
	size                             image.Point
	region                           [4]float64
	bins                             [gradientCellCount]batchBin
	strengths                        gradientHistogram
	accepted, rejected, incompatible int
}

// NewVignetteCalibrator constructs a bounded, incremental batch calibrator.
func NewVignetteCalibrator(values ...VignetteEstimateOptions) (*VignetteCalibrator, error) {
	o, err := configValue("VignetteCalibrator", DefaultVignetteEstimateOptions(), values)
	if err != nil {
		return nil, err
	}
	if err := validateVignetteOptions(o); err != nil {
		return nil, err
	}
	return &VignetteCalibrator{options: o}, nil
}

// Add analyzes one image and discards its pixels. Incompatible images and images with
// insufficient coverage count as rejected. Invalid inputs and cancellation return errors.
func (c *VignetteCalibrator) Add(ctx context.Context, src image.Image) error {
	if c.options.SampleSize == 0 {
		return fmt.Errorf("construct the calibrator with NewVignetteCalibrator")
	}
	b, err := bounds(ctx, src)
	if err != nil {
		return err
	}
	r, err := regionWithin(b, c.options.AnalysisRegion)
	if err != nil {
		if c.accepted > 0 {
			c.incompatible++
			c.rejected++
			return nil
		}
		return err
	}
	size := b.Size()
	w, h := float64(size.X), float64(size.Y)
	region := [4]float64{float64(r.Min.X-b.Min.X) / w, float64(r.Min.Y-b.Min.Y) / h, float64(r.Max.X-b.Min.X) / w, float64(r.Max.Y-b.Min.Y) / h}
	if c.accepted > 0 {
		changed := math.Abs(w/h/(float64(c.size.X)/float64(c.size.Y))-1) > .01
		for i, v := range region {
			changed = changed || math.Abs(v-c.region[i]) > .015
		}
		if changed {
			c.incompatible++
			c.rejected++
			return nil
		}
	}
	s, err := sampleImage(ctx, src, r, c.options.SampleSize)
	if err != nil {
		return err
	}
	bins, err := vignetteBins(ctx, s)
	if err != nil {
		return err
	}
	points, _ := makeFitPoints(bins, size)
	if len(points) == 0 {
		c.rejected++
		return nil
	}
	p := DefaultVignetteProfile()
	p.Strength, p.MaxGain = .5, max(1.5, c.options.MaxGain)
	model := newRadialModel(p, size.X, size.Y)
	var dot, norm float64
	for _, b := range points {
		x, y := modelGradient(model, b.u, b.v)
		dot += b.weight * (x*b.gx + y*b.gy)
		norm += b.weight * (x*x + y*y)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.accepted == 0 {
		c.size, c.region = size, region
	}
	if norm > 0 {
		c.strengths.add(dot / norm)
	} else {
		c.strengths.add(0)
	}
	for i, b := range bins {
		if b.count == 0 {
			continue
		}
		aggregate := &c.bins[i]
		aggregate.gx.add(b.gx)
		aggregate.gy.add(b.gy)
		aggregate.u += b.u
		aggregate.v += b.v
		aggregate.count++
	}
	c.accepted++
	return nil
}

// Result fits the aggregated profile without modifying the accumulated state.
func (c *VignetteCalibrator) Result(ctx context.Context) (VignetteEstimate, error) {
	if ctx == nil {
		return VignetteEstimate{}, fmt.Errorf("nil context")
	}
	if err := ctx.Err(); err != nil {
		return VignetteEstimate{}, err
	}
	if c.options.SampleSize == 0 {
		return VignetteEstimate{}, fmt.Errorf("construct the calibrator with NewVignetteCalibrator")
	}
	var bins [gradientCellCount]gradientBin
	for i := range c.bins {
		if err := ctx.Err(); err != nil {
			return VignetteEstimate{}, err
		}
		b := &c.bins[i]
		if b.count == 0 || b.count < (c.accepted+2)/3 {
			continue
		}
		n := float64(b.count)
		bins[i] = gradientBin{u: b.u / n, v: b.v / n, gx: b.gx.quantile(.5, b.count), gy: b.gy.quantile(.5, b.count), count: b.count}
	}
	e, err := fitVignette(ctx, bins, c.size, c.options.MaxGain)
	if err != nil {
		return VignetteEstimate{}, err
	}
	e.Accepted, e.Rejected = c.accepted, c.rejected
	if c.incompatible > 0 {
		e.Warnings = append(e.Warnings, fmt.Sprintf("%d image(s) had incompatible aspect ratio or analysis region", c.incompatible))
	}
	if c.rejected > c.incompatible {
		e.Warnings = append(e.Warnings, fmt.Sprintf("%d image(s) had insufficient gradient coverage", c.rejected-c.incompatible))
	}
	if c.accepted >= 3 {
		low, high := c.strengths.quantile(.15, c.accepted), c.strengths.quantile(.85, c.accepted)
		if high-low > .8*max(1, math.Abs(high+low)/2) {
			e.Warnings = append(e.Warnings, "batch images disagree on the strength of the optical falloff")
			e.Confidence *= .7
			if e.Confidence < .65 {
				e.Profile.Strength = 0
			}
		}
	}
	return e, ctx.Err()
}

// Reset discards all accumulated statistics and keeps the configured options.
func (c *VignetteCalibrator) Reset() {
	*c = VignetteCalibrator{options: c.options}
}

// CalibrateVignette estimates a shared profile over a collection of images.
func CalibrateVignette(ctx context.Context, images []image.Image, values ...VignetteEstimateOptions) (VignetteEstimate, error) {
	c, err := NewVignetteCalibrator(values...)
	if err != nil {
		return VignetteEstimate{}, err
	}
	for i, src := range images {
		if err := c.Add(ctx, src); err != nil {
			return VignetteEstimate{}, fmt.Errorf("calibration image %d: %w", i+1, err)
		}
	}
	return c.Result(ctx)
}
