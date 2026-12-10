package filters

import (
	"context"
	"fmt"
	"image"
)

// ColorCastConfig controls residual chromatic bias. Manual gains are in [.25,4]
// and offsets in [-.25,.25] linear-light units. Blend and MinConfidence are in [0,1].
type ColorCastConfig struct {
	Mode                          Mode
	Gains, Offsets                [3]float64
	Blend, MaxGain, MinConfidence float64
	Protection                    Protection
}

// ColorCast corrects residual per-channel bias.
type ColorCast struct{ config ColorCastConfig }

// DefaultColorCastConfig selects conservative automatic cast removal.
func DefaultColorCastConfig() ColorCastConfig {
	return ColorCastConfig{Mode: Auto, Gains: [3]float64{1, 1, 1}, Blend: .5, MaxGain: 1.5, MinConfidence: .8}
}

// NewColorCast constructs an automatic or manual cast correction.
func NewColorCast(values ...ColorCastConfig) (ColorCast, error) {
	c, err := configValue("ColorCast", DefaultColorCastConfig(), values)
	if err != nil {
		return ColorCast{}, err
	}
	if err := validateColorConfig(c.Mode, c.Protection, c.Gains, c.Blend, c.MaxGain, c.MinConfidence); err != nil {
		return ColorCast{}, err
	}
	for _, v := range c.Offsets {
		if !inRange(v, -.25, .25) {
			return ColorCast{}, fmt.Errorf("channel offset must be in [-.25,.25]")
		}
	}
	return ColorCast{config: c}, nil
}

// Config returns the configured cast correction.
func (f ColorCast) Config() ColorCastConfig { return f.config }

// Apply corrects neutral-sample bias or applies the manual gains and offsets.
func (f ColorCast) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "ColorCast"}
	gain, offset := rgb(c.Gains), rgb(c.Offsets)
	if c.Mode == Auto {
		s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
		if err != nil {
			return Result{}, err
		}
		_, bias, confidence, err := neutralEvidence(ctx, s)
		if err != nil {
			return Result{}, err
		}
		if confidence == 0 || confidence < c.MinConfidence {
			return weakEstimate(ctx, src, d, confidence, "insufficient evidence for a residual color cast")
		}
		d.Confidence = &confidence
		gain, offset = rgb{1, 1, 1}, rgb{}
		if bias.high()-bias.low() > .009 {
			for i, v := range bias {
				offset[i] = -v
			}
		}
	}
	if c.Blend == 0 || gain == (rgb{1, 1, 1}) && offset == (rgb{}) {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		q := p
		weight := 1.0
		if c.Mode == Auto {
			y := p.luminance()
			weight = min(1, y/.18, (1-y)/.35)
		}
		for i, v := range p {
			target := v*gain[i] + offset[i]*weight
			if c.Mode == Auto {
				target = clamp(target, v/c.MaxGain, v*c.MaxGain)
			}
			q[i] = v + c.Blend*(target-v)
		}
		if c.Protection == ProtectGamut {
			// Reduce chroma only as much as needed after the additive correction.
			q = q.adjustChroma(unit(q.luminance()), 1, c.Protection)
		}
		return q
	})
}
