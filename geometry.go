package filters

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"math"
)

// CanvasPolicy controls the output dimensions of a rotation.
type CanvasPolicy uint8

const (
	KeepCanvas    CanvasPolicy = iota // Keep the original width and height.
	InscribedCrop                     // Center a rectangle contained inside the rotated image.
	ExpandCanvas                      // Include the entire rotated image.
)

// Interpolation controls arbitrary-angle resampling.
type Interpolation uint8

const (
	Bilinear        Interpolation = iota // Alpha-weighted, linear-light interpolation.
	NearestNeighbor                      // Copy the nearest source sample exactly.
)

// CropConfig selects a rectangle in absolute source coordinates. Zero selects the full image.
type CropConfig struct{ Rect image.Rectangle }

// Crop copies a rectangular part of an image.
type Crop struct{ config CropConfig }

// DefaultCropConfig selects the full image.
func DefaultCropConfig() CropConfig { return CropConfig{} }

// NewCrop constructs a rectangular crop.
func NewCrop(values ...CropConfig) (Crop, error) {
	c, err := configValue("Crop", DefaultCropConfig(), values)
	if err == nil && c.Rect != (image.Rectangle{}) && c.Rect.Empty() {
		err = fmt.Errorf("invalid crop rectangle %v", c.Rect)
	}
	if err != nil {
		return Crop{}, err
	}
	return Crop{config: c}, nil
}

// Config returns the configured crop rectangle.
func (f Crop) Config() CropConfig { return f.config }

// Apply copies the selected rectangle to a zero-origin image.
func (f Crop) Apply(ctx context.Context, src image.Image) (Result, error) {
	return applyCrop(ctx, src, f.config.Rect, Diagnostics{Filter: "Crop"})
}

func applyCrop(ctx context.Context, src image.Image, r image.Rectangle, d Diagnostics) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	if r == (image.Rectangle{}) {
		r = b
	}
	if r.Empty() || !r.In(b) {
		return Result{}, fmt.Errorf("crop %v must be inside image bounds %v", r, b)
	}
	d.Applied = r != b || b.Min != (image.Point{})
	d.Crop = &r
	return copyRegion(ctx, src, r, image.Point{}, d)
}

// FlipConfig selects reflection across the horizontal or vertical image dimensions.
type FlipConfig struct{ Horizontal, Vertical bool }

// Flip reflects source pixels without interpolation.
type Flip struct{ config FlipConfig }

// DefaultFlipConfig selects neither reflection.
func DefaultFlipConfig() FlipConfig { return FlipConfig{} }

// NewFlip constructs a pixel-exact reflection.
func NewFlip(values ...FlipConfig) (Flip, error) {
	c, err := configValue("Flip", DefaultFlipConfig(), values)
	return Flip{config: c}, err
}

// Config returns the configured reflection axes.
func (f Flip) Config() FlipConfig { return f.config }

// Apply reflects the source on the selected axes.
func (f Flip) Apply(ctx context.Context, src image.Image) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	d := Diagnostics{Filter: "Flip", Applied: f.config.Horizontal || f.config.Vertical}
	if !d.Applied {
		return copyRegion(ctx, src, b, b.Min, d)
	}
	return renderGeometry(ctx, b.Dx(), b.Dy(), d, func(x, y int) color.NRGBA64 {
		if f.config.Horizontal {
			x = b.Dx() - 1 - x
		}
		if f.config.Vertical {
			y = b.Dy() - 1 - y
		}
		return straightAt(src, b.Min.X+x, b.Min.Y+y)
	})
}

// RotateConfig describes a clockwise angle in [-180,180] degrees and output geometry.
type RotateConfig struct {
	AngleDegrees  float64
	Canvas        CanvasPolicy
	Interpolation Interpolation
	Fill          color.NRGBA64
}

// Rotate applies a clockwise rotation.
type Rotate struct{ config RotateConfig }

// DefaultRotateConfig keeps the original canvas with bilinear interpolation and transparent fill.
func DefaultRotateConfig() RotateConfig { return RotateConfig{} }

// NewRotate constructs a rotation.
func NewRotate(values ...RotateConfig) (Rotate, error) {
	c, err := configValue("Rotate", DefaultRotateConfig(), values)
	if err != nil {
		return Rotate{}, err
	}
	if err := validateGeometry(c.AngleDegrees, c.Canvas, c.Interpolation); err != nil {
		return Rotate{}, err
	}
	return Rotate{config: c}, nil
}

// Config returns the configured rotation.
func (f Rotate) Config() RotateConfig { return f.config }

// Apply rotates the source. Multiples of 90 degrees use exact pixel indexing.
func (f Rotate) Apply(ctx context.Context, src image.Image) (Result, error) {
	return rotate(ctx, src, f.config, Diagnostics{Filter: "Rotate"})
}

func validateGeometry(angle float64, canvas CanvasPolicy, interp Interpolation) error {
	if err := field("angle in degrees", angle, -180, 180); err != nil {
		return err
	}
	if canvas > ExpandCanvas || interp > NearestNeighbor {
		return fmt.Errorf("invalid canvas or interpolation policy")
	}
	return nil
}

func renderGeometry(ctx context.Context, w, h int, d Diagnostics, at func(int, int) color.NRGBA64) (Result, error) {
	if err := checkSize(uint(w), uint(h)); err != nil {
		return Result{}, err
	}
	dst := image.NewNRGBA64(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			if (y*w+x)&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
			}
			dst.SetNRGBA64(x, y, at(x, y))
		}
	}
	return finish(ctx, dst, d)
}

func rotate(ctx context.Context, src image.Image, c RotateConfig, d Diagnostics) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	d.AngleDegrees = &c.AngleDegrees
	if c.AngleDegrees == 0 {
		return copyRegion(ctx, src, b, b.Min, d)
	}
	d.Applied = true
	w, h := b.Dx(), b.Dy()
	if math.Mod(c.AngleDegrees, 90) == 0 {
		turns := (int(c.AngleDegrees/90) + 4) % 4
		rw, rh := w, h
		if turns%2 != 0 {
			rw, rh = h, w
		}
		ow, oh := rw, rh
		if c.Canvas == KeepCanvas {
			ow, oh = w, h
		}
		offsetX, offsetY := (rw-ow)/2, (rh-oh)/2
		return renderGeometry(ctx, ow, oh, d, func(x, y int) color.NRGBA64 {
			x, y = x+offsetX, y+offsetY
			if x < 0 || y < 0 || x >= rw || y >= rh {
				return c.Fill
			}
			switch turns {
			case 1:
				x, y = y, h-1-x
			case 2:
				x, y = w-1-x, h-1-y
			case 3:
				x, y = w-1-y, x
			}
			return straightAt(src, b.Min.X+x, b.Min.Y+y)
		})
	}
	sin, cos := math.Sincos(c.AngleDegrees * math.Pi / 180)
	a, s := math.Abs(cos), math.Abs(sin)
	wf, hf := float64(w), float64(h)
	ow, oh := w, h
	switch c.Canvas {
	case ExpandCanvas:
		ow, oh = int(math.Ceil(wf*a+hf*s)), int(math.Ceil(wf*s+hf*a))
	case InscribedCrop:
		cw, ch := inscribedSize(wf, hf, a, s)
		ow, oh = max(1, int(math.Floor(cw))), max(1, int(math.Floor(ch)))
	}
	return renderGeometry(ctx, ow, oh, d, func(x, y int) color.NRGBA64 {
		dx, dy := float64(x)-float64(ow-1)/2, float64(y)-float64(oh-1)/2
		sx, sy := cos*dx+sin*dy+float64(w-1)/2, -sin*dx+cos*dy+float64(h-1)/2
		if c.Canvas == InscribedCrop {
			sx, sy = clamp(sx, 0, float64(w-1)), clamp(sy, 0, float64(h-1))
		}
		return resample(src, b, c, sx, sy)
	})
}

func inscribedSize(w, h, cos, sin float64) (float64, float64) {
	short, long := min(w, h), max(w, h)
	if short <= 2*sin*cos*long || math.Abs(cos-sin) < 1e-12 {
		if w >= h {
			return short / (2 * sin), short / (2 * cos)
		}
		return short / (2 * cos), short / (2 * sin)
	}
	denominator := cos*cos - sin*sin
	return (w*cos - h*sin) / denominator, (h*cos - w*sin) / denominator
}

func resample(src image.Image, b image.Rectangle, c RotateConfig, x, y float64) color.NRGBA64 {
	at := func(x, y int) color.NRGBA64 {
		if x < 0 || y < 0 || x >= b.Dx() || y >= b.Dy() {
			return c.Fill
		}
		return straightAt(src, b.Min.X+x, b.Min.Y+y)
	}
	if c.Interpolation == NearestNeighbor {
		return at(int(math.Floor(x+.5)), int(math.Floor(y+.5)))
	}
	left, top := int(math.Floor(x)), int(math.Floor(y))
	fx, fy := x-float64(left), y-float64(top)
	var sum linearPixel
	for j, wy := range [2]float64{1 - fy, fy} {
		for i, wx := range [2]float64{1 - fx, fx} {
			p := linear(at(left+i, top+j))
			weight := wx * wy * p.alpha
			sum.alpha += weight
			for k, v := range p.rgb {
				sum.rgb[k] += v * weight
			}
		}
	}
	if sum.alpha == 0 {
		return color.NRGBA64{}
	}
	for k := range sum.rgb {
		sum.rgb[k] /= sum.alpha
	}
	// Preserve hidden RGB when a positive alpha rounds to transparent.
	if sum.alpha*65535 < 0.5 {
		return sum.encodedExact()
	}
	return sum.encoded()
}

// StraightenConfig controls manual or automatic clockwise tilt correction in degrees.
// MaxAngle limits automatic corrections to (0,45].
type StraightenConfig struct {
	Mode                                  Mode
	AngleDegrees, MaxAngle, MinConfidence float64
	Canvas                                CanvasPolicy
	Interpolation                         Interpolation
	Fill                                  color.NRGBA64
}

// Straighten corrects a small image tilt.
type Straighten struct{ config StraightenConfig }

// DefaultStraightenConfig estimates corrections up to five degrees on the original canvas.
func DefaultStraightenConfig() StraightenConfig {
	return StraightenConfig{Mode: Auto, MaxAngle: 5, MinConfidence: .85}
}

// NewStraighten constructs a tilt correction.
func NewStraighten(values ...StraightenConfig) (Straighten, error) {
	c, err := configValue("Straighten", DefaultStraightenConfig(), values)
	if err != nil {
		return Straighten{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Straighten{}, err
	}
	if err := validateGeometry(c.AngleDegrees, c.Canvas, c.Interpolation); err != nil {
		return Straighten{}, err
	}
	if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return Straighten{}, err
	}
	if (c.Mode == Auto || c.MaxAngle != 0) && !inRange(c.MaxAngle, .01, 45) {
		return Straighten{}, fmt.Errorf("maximum angle must be between 0.01 and 45 degrees")
	}
	return Straighten{config: c}, nil
}

// Config returns the configured tilt correction.
func (f Straighten) Config() StraightenConfig { return f.config }

// StraightenEstimate reports the corrective angle, not the measured tilt.
type StraightenEstimate struct {
	AngleDegrees, Confidence float64
	Applicable               bool
	Warnings                 []string
}

// EstimateStraighten measures a correction without rendering an image.
// A manual configuration returns its configured correction.
func EstimateStraighten(ctx context.Context, src image.Image, values ...StraightenConfig) (StraightenEstimate, error) {
	f, err := NewStraighten(values...)
	if err != nil {
		return StraightenEstimate{}, err
	}
	return f.estimate(ctx, src)
}

func (f Straighten) estimate(ctx context.Context, src image.Image) (StraightenEstimate, error) {
	c := f.config
	if c.Mode != Auto {
		if _, err := bounds(ctx, src); err != nil {
			return StraightenEstimate{}, err
		}
		return StraightenEstimate{AngleDegrees: c.AngleDegrees, Applicable: c.AngleDegrees != 0}, nil
	}
	s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
	if err != nil {
		return StraightenEstimate{}, err
	}
	tilt, confidence, err := estimateTilt(ctx, s, c.MaxAngle)
	if err != nil {
		return StraightenEstimate{}, err
	}

	e := StraightenEstimate{Confidence: confidence}
	if confidence < c.MinConfidence || confidence == 0 {
		e.Warnings = []string{"insufficient evidence for a dominant tilt"}
	} else if math.Abs(tilt) >= .15 {
		e.AngleDegrees = -tilt
		e.Applicable = true
	}
	return e, ctx.Err()
}

// Apply corrects a manual angle or a dominant tilt supported by image edges.
func (f Straighten) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Straighten"}
	angle := c.AngleDegrees
	if c.Mode == Auto {

		e, err := f.estimate(ctx, src)
		if err != nil {
			return Result{}, err
		}
		confidence := e.Confidence
		d.Confidence = &confidence
		if !e.Applicable {
			d.Warnings = e.Warnings
			return skip(ctx, src, d)
		}
		angle = e.AngleDegrees

	}
	return rotate(ctx, src, RotateConfig{AngleDegrees: angle, Canvas: c.Canvas, Interpolation: c.Interpolation, Fill: c.Fill}, d)
}

func estimateTilt(ctx context.Context, s sampledImage, limit float64) (float64, float64, error) {
	type edgeSample struct {
		x, y, weight float64
		axis         int
	}
	var edges []edgeSample
	var totals [2]float64
	scale := float64(max(s.width, s.height)) / float64(max(s.region.Dx(), s.region.Dy()))
	dx := float64(s.region.Dx()) * scale / float64(s.width)
	dy := float64(s.region.Dy()) * scale / float64(s.height)
	for y := 0; y < s.height-1; y++ {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		for x := 0; x < s.width-1; x++ {
			i := y*s.width + x
			p, right, bottom := s.pixels[i], s.pixels[i+1], s.pixels[i+s.width]
			if min(p.alpha, right.alpha, bottom.alpha) < .8 {
				continue
			}
			lum := p.luminance()
			gx, gy := math.Abs(right.luminance()-lum), math.Abs(bottom.luminance()-lum)
			px, py := dx*(float64(x)-float64(s.width-1)/2), dy*(float64(y)-float64(s.height-1)/2)
			switch {
			case gy > max(.025, 1.4*gx):
				edges = append(edges, edgeSample{px, py + dy/2, min(.25, gy), 0})
			case gx > max(.025, 1.4*gy):
				edges = append(edges, edgeSample{px + dx/2, py, min(.25, gx), 1})
			}
		}
	}
	if len(edges) < 24 {
		return 0, 0, nil
	}
	if len(edges) > 16000 {
		n := len(edges)
		for i := range 16000 {
			edges[i] = edges[int64(i)*int64(n)/16000]
		}
		edges = edges[:16000]
	}
	for _, e := range edges {
		totals[e.axis] += e.weight
	}

	// Vote by line intercept. Edge direction alone is quantized by stair steps on shallow tilts.
	const binWidth = 1.5
	span := int(math.Ceil(math.Hypot(float64(s.width)*dx, float64(s.height)*dy)/binWidth)) + 4
	bins := [2][]float64{make([]float64, span), make([]float64, span)}
	intercept := func(e edgeSample, sin, cos float64) float64 {
		if e.axis == 0 {
			return e.y*cos - e.x*sin
		}
		return e.x*cos + e.y*sin
	}
	vote := func(angle float64) float64 {
		clear(bins[0])
		clear(bins[1])
		sin, cos := math.Sincos(angle * math.Pi / 180)
		for _, e := range edges {
			f := intercept(e, sin, cos)/binWidth + float64(span-1)/2
			j := int(f)
			frac := f - float64(j)
			bins[e.axis][j] += (1 - frac) * e.weight
			bins[e.axis][j+1] += frac * e.weight
		}
		var score float64
		for _, axis := range bins {
			for i := 1; i < len(axis)-1; i++ {
				mass := axis[i] + .5*(axis[i-1]+axis[i+1])
				score += mass * mass
			}
		}
		return score
	}

	const step = .25
	radius := int(math.Ceil(min(45, limit+2) / step))
	scores := make([]float64, 2*radius+1)
	var peak float64
	best := radius
	for i := range scores {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		scores[i] = vote(float64(i-radius) * step)
		if scores[i] > peak {
			best, peak = i, scores[i]
		}
	}
	angle := float64(best-radius) * step
	if best == 0 || best == len(scores)-1 || math.Abs(angle) > limit+.5*step {
		return 0, 0, nil
	}
	// Interpolate the peak before checking the configured angle limit.
	left, right := scores[best-1], scores[best+1]
	if curvature := 2*peak - left - right; curvature > 0 {
		angle += .5 * step * (right - left) / curvature
	}
	if math.Abs(angle) > limit {
		return 0, 0, nil
	}
	var second float64
	for i, score := range scores {
		if math.Abs(float64(i-best))*step >= 1.25 {
			second = max(second, score)
		}
	}
	vote(angle)
	var lineMass float64
	var lineAxis, lineIndex int
	for axis, bin := range bins {
		for i := 1; i < len(bin)-1; i++ {
			if mass := bin[i-1] + bin[i] + bin[i+1]; mass > lineMass {
				lineMass, lineAxis, lineIndex = mass, axis, i
			}
		}
	}
	sin, cos := math.Sincos(angle * math.Pi / 180)
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, e := range edges {
		if e.axis == lineAxis && math.Abs(intercept(e, sin, cos)/binWidth+float64(span-1)/2-float64(lineIndex)) < 1.5 {
			along := e.x*cos + e.y*sin
			if lineAxis == 1 {
				along = e.y*cos - e.x*sin
			}
			lo, hi = min(lo, along), max(hi, along)
		}
	}
	length := float64(s.width) * dx
	if lineAxis == 1 {
		length = float64(s.height) * dy
	}
	if hi-lo < .35*length || lineMass < .04*totals[lineAxis] || second >= .90*peak {
		return 0, 0, nil
	}
	confidence := unit(.70 + .33*(1-second/peak) + .09*min(1, (hi-lo)/length))
	return angle, confidence, ctx.Err()
}
