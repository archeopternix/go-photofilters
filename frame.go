package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

// BlackFrameConfig controls detection in linear luminance or a manual crop in source coordinates.
// MaxCrop is a fraction of each dimension. MinRun and Safety are in source pixels.
type BlackFrameConfig struct {
	Mode                                        Mode
	Threshold, Coverage, MaxCrop, MinConfidence float64
	MinRun, Safety                              int
	DetectGray, DetectWhite                     bool
	Rect                                        image.Rectangle
}

// BlackFrame detects and removes scanner borders.
type BlackFrame struct{ config BlackFrameConfig }

// FrameEstimate reports a source rectangle and the evidence for removing its edges.
type FrameEstimate struct {
	Rect       image.Rectangle
	Confidence float64
	Warnings   []string
}

// DefaultBlackFrameConfig detects dark and neutral gray frames conservatively.
func DefaultBlackFrameConfig() BlackFrameConfig {
	return BlackFrameConfig{Mode: Auto, Threshold: .05, Coverage: .95, MaxCrop: .15, MinConfidence: .90, MinRun: 2, Safety: 1, DetectGray: true}
}

// NewBlackFrame constructs a border detector or a manual rectangle crop.
func NewBlackFrame(values ...BlackFrameConfig) (BlackFrame, error) {
	c, err := configValue("BlackFrame", DefaultBlackFrameConfig(), values)
	if err != nil {
		return BlackFrame{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return BlackFrame{}, err
	}
	if c.Mode == Manual && c.Rect.Empty() {
		return BlackFrame{}, fmt.Errorf("manual black frame removal requires a crop rectangle")
	}
	if c.Rect != (image.Rectangle{}) && c.Rect.Empty() {
		return BlackFrame{}, fmt.Errorf("invalid frame crop rectangle %v", c.Rect)
	}
	if err := validateFinite(c.Threshold, c.Coverage, c.MaxCrop, c.MinConfidence); err != nil {
		return BlackFrame{}, err
	}
	if c.Mode == Auto && c.Rect == (image.Rectangle{}) {
		for _, v := range []struct {
			name          string
			value, lo, hi float64
		}{
			{"threshold", c.Threshold, 0, .25}, {"coverage", c.Coverage, .5, 1}, {"maximum crop fraction", c.MaxCrop, 0, .25}, {"minimum confidence", c.MinConfidence, 0, 1},
		} {
			if err := field(v.name, v.value, v.lo, v.hi); err != nil {
				return BlackFrame{}, err
			}
		}
		if c.MinRun < 1 || c.Safety < 0 {
			return BlackFrame{}, fmt.Errorf("minimum run must be positive and safety must be nonnegative")
		}
	}
	return BlackFrame{config: c}, nil
}

// Config returns the configured detector.
func (f BlackFrame) Config() BlackFrameConfig { return f.config }

// DetectBlackFrame estimates the interior without cropping the source.
func DetectBlackFrame(ctx context.Context, src image.Image, values ...BlackFrameConfig) (FrameEstimate, error) {
	f, err := NewBlackFrame(values...)
	if err != nil {
		return FrameEstimate{}, err
	}
	return f.detect(ctx, src)
}

// Apply crops a detected frame or returns an independent copy when the evidence is weak.
func (f BlackFrame) Apply(ctx context.Context, src image.Image) (Result, error) {
	e, err := f.detect(ctx, src)
	if err != nil {
		return Result{}, err
	}
	d := Diagnostics{Filter: "BlackFrame", Warnings: e.Warnings, Crop: &e.Rect}
	if f.config.Rect == (image.Rectangle{}) {
		d.Confidence = &e.Confidence
	}
	if e.Rect == src.Bounds() {
		return skip(ctx, src, d)
	}
	return applyCrop(ctx, src, e.Rect, d)
}

func (f BlackFrame) detect(ctx context.Context, src image.Image) (FrameEstimate, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return FrameEstimate{}, err
	}
	c := f.config
	if c.Rect != (image.Rectangle{}) {
		if c.Rect.Empty() || !c.Rect.In(b) {
			return FrameEstimate{}, fmt.Errorf("frame crop %v must be inside image bounds %v", c.Rect, b)
		}
		return FrameEstimate{Rect: c.Rect, Confidence: 1}, nil
	}
	r := b
	confidence := 1.0
	var detected [4]bool
	for edge := range 4 {
		length, depth := b.Dx(), b.Dy()
		if edge >= 2 {
			length, depth = depth, length
		}
		limit := int(float64(depth) * c.MaxCrop)
		if limit < c.MinRun || length < 8 {
			continue
		}
		// Trim a small strip at each end so adjoining borders and wedges do not drive detection.
		trim := length / 16
		at := func(along, in int) linearPixel {
			x, y := along, in
			switch edge {
			case 1:
				y = b.Dy() - 1 - in
			case 2:
				x, y = in, along
			case 3:
				x, y = b.Dx()-1-in, along
			}
			return linear(straightAt(src, b.Min.X+x, b.Min.Y+y))
		}
		var average float64
		for i := trim; i < length-trim; i++ {
			if i&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return FrameEstimate{}, err
				}
			}
			average += at(i, 0).luminance()
		}
		average /= float64(length - 2*trim)
		dark := average <= c.Threshold+.015
		gray := c.DetectGray && !dark && average < .8
		white := c.DetectWhite && average >= .8
		if !dark && !gray && !white {
			continue
		}
		var run int
		var borderLevel, edgeConfidence float64
		for in := 0; in <= min(limit+2, depth-1); in++ {
			if err := ctx.Err(); err != nil {
				return FrameEstimate{}, err
			}
			var match, visible int
			var sum, squares, matchingSum, matchingSquares float64
			for i := trim; i < length-trim; i++ {
				if i&1023 == 0 {
					if err := ctx.Err(); err != nil {
						return FrameEstimate{}, err
					}
				}
				p := at(i, in)
				if p.alpha < .8 {
					continue
				}
				visible++
				y := p.luminance()
				sum, squares = sum+y, squares+y*y
				if dark && y <= c.Threshold && math.Abs(y-average) <= .045 ||
					(gray || white) && p.high()-p.low() <= .045 && math.Abs(y-average) <= .025 {
					match++
					matchingSum, matchingSquares = matchingSum+y, matchingSquares+y*y
				}
			}
			coverage := float64(match) / float64(length-2*trim)
			if coverage >= c.Coverage {
				if in >= limit {
					break
				}
				matchingMean := matchingSum / float64(match)
				if matchingSquares/float64(match)-matchingMean*matchingMean > .018*.018 {
					break
				}
				run++
				borderLevel += matchingMean
				continue
			}
			if run < c.MinRun || coverage > c.Coverage*.65 || visible < (length-2*trim)*3/4 {
				break
			}
			mean := sum / float64(visible)
			deviation := math.Sqrt(max(0, squares/float64(visible)-mean*mean))
			transition := mean - borderLevel/float64(run)
			if !dark {
				transition = math.Abs(transition)
			}
			if transition < .035 || dark && deviation < .013 {
				break
			}
			edgeConfidence = min(.995, .87+.12*unit(transition/.18)+.05*unit(deviation/.08))
			break
		}
		if edgeConfidence < c.MinConfidence || edgeConfidence == 0 {
			continue
		}
		inset := run + min(c.Safety, limit-run)
		detected[edge] = true
		confidence = min(confidence, edgeConfidence)
		switch edge {
		case 0:
			r.Min.Y += inset
		case 1:
			r.Max.Y -= inset
		case 2:
			r.Min.X += inset
		case 3:
			r.Max.X -= inset
		}
	}
	if err := ctx.Err(); err != nil {
		return FrameEstimate{}, err
	}
	if r == b || r.Dx() < max(2, b.Dx()/2) || r.Dy() < max(2, b.Dy()/2) {
		return FrameEstimate{Rect: b, Warnings: []string{"insufficient evidence for a removable frame"}}, nil
	}
	if detected[0] && detected[1] && !detected[2] && !detected[3] && b.Dx() > b.Dy() &&
		math.Abs(float64((r.Min.Y-b.Min.Y)-(b.Max.Y-r.Max.Y))) <= 1 {
		return FrameEstimate{Rect: b, Warnings: []string{"symmetric horizontal strips may be part of the image"}}, nil
	}
	return FrameEstimate{Rect: r, Confidence: confidence}, nil
}
