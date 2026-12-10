package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

// WhiteBalanceConfig controls manual RGB gains in [.25,4] or estimation from neutral midtones.
// Blend and MinConfidence are in [0,1]. MaxGain limits automatic channel corrections to [1,4].
type WhiteBalanceConfig struct {
	Mode                          Mode
	Gains                         [3]float64
	Blend, MaxGain, MinConfidence float64
	Protection                    Protection
}

// WhiteBalance corrects channel gain differences while preserving neutral sample luminance.
type WhiteBalance struct{ config WhiteBalanceConfig }

// DefaultWhiteBalanceConfig selects conservative automatic white balance.
func DefaultWhiteBalanceConfig() WhiteBalanceConfig {
	return WhiteBalanceConfig{Mode: Auto, Gains: [3]float64{1, 1, 1}, Blend: .5, MaxGain: 1.5, MinConfidence: .8}
}

// NewWhiteBalance constructs an automatic or manual white balance filter.
func NewWhiteBalance(values ...WhiteBalanceConfig) (WhiteBalance, error) {
	c, err := configValue("WhiteBalance", DefaultWhiteBalanceConfig(), values)
	if err != nil {
		return WhiteBalance{}, err
	}
	if err := validateColorConfig(c.Mode, c.Protection, c.Gains, c.Blend, c.MaxGain, c.MinConfidence); err != nil {
		return WhiteBalance{}, err
	}
	return WhiteBalance{config: c}, nil
}

// Config returns the configured white balance.
func (f WhiteBalance) Config() WhiteBalanceConfig { return f.config }

// Apply corrects supported illuminant bias or applies the manual channel gains.
func (f WhiteBalance) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "WhiteBalance"}
	gain := rgb(c.Gains)
	if c.Mode == Auto {
		s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
		if err != nil {
			return Result{}, err
		}
		strong, _, confidence, err := neutralEvidence(ctx, s)
		if err != nil {
			return Result{}, err
		}
		if confidence == 0 || confidence < c.MinConfidence {
			return weakEstimate(ctx, src, d, confidence, "insufficient evidence for a neutral illuminant")
		}
		d.Confidence = &confidence
		gain = rgb{1, 1, 1}
		strength := strong.high() - strong.low()
		if strength > .016 {
			var neutral rgb
			for i, v := range strong {
				neutral[i] = 1 + v
				gain[i] = clamp(1/(1+v), 1/c.MaxGain, c.MaxGain)
			}
			normalize := neutral.luminance() / neutral.withGains(gain, ClipGamut).luminance()
			for i, v := range gain {
				gain[i] = clamp(v*normalize, 1/c.MaxGain, c.MaxGain)
			}
		}
	}
	for i, v := range gain {
		gain[i] = 1 + c.Blend*(v-1)
	}
	if gain == (rgb{1, 1, 1}) {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb { return p.withGains(gain, c.Protection) })
}

func validateColorConfig(mode Mode, policy Protection, gains [3]float64, blend, maxGain, confidence float64) error {
	if err := validateMode(mode); err != nil {
		return err
	}
	if err := validateProtection(policy); err != nil {
		return err
	}
	if err := field("blend", blend, 0, 1); err != nil {
		return err
	}
	if err := validateFinite(gains[0], gains[1], gains[2], maxGain, confidence); err != nil {
		return err
	}
	if mode == Auto {
		if err := field("maximum automatic gain", maxGain, 1, 4); err != nil {
			return err
		}
		return field("minimum confidence", confidence, 0, 1)
	}
	for i, v := range gains {
		if !inRange(v, .25, 4) {
			return fmt.Errorf("channel %d gain must be in [.25,4]", i+1)
		}
	}
	return nil
}

// Relative and absolute channel biases share the same neutral-pixel evidence.
func neutralEvidence(ctx context.Context, s sampledImage) (relative, absolute rgb, confidence float64, err error) {
	var rel, abs [3][]float64
	var seen, bands, quadrants int
	var mean rgb
	for i, p := range s.pixels {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return rgb{}, rgb{}, 0, err
			}
		}
		y := p.luminance()
		if p.alpha < .75 || y < .08 || y > .78 || p.high() > .96 {
			continue
		}
		seen++
		for j, v := range p.rgb {
			mean[j] += (v - y) / y
		}
		if (p.high()-p.low())/y > .28 {
			continue
		}
		// Strong warm hues are weak evidence of a neutral surface.
		if p.rgb[0] > p.rgb[1]*1.14 && p.rgb[1] > p.rgb[2]*1.1 {
			continue
		}
		x, row := i%s.width, i/s.width
		if x > 0 && x < s.width-1 && row > 0 && row < s.height-1 {
			var neighbors int
			for _, j := range [4]int{i - 1, i + 1, i - s.width, i + s.width} {
				q := s.pixels[j]
				if q.alpha > .7 && math.Abs(q.luminance()-y) < .12 && q.high()-q.low() < .32*y {
					neighbors++
				}
			}
			if neighbors < 2 {
				continue
			}
		}
		for j, v := range p.rgb {
			rel[j] = append(rel[j], (v-y)/y)
			abs[j] = append(abs[j], v-y)
		}
		bands |= 1 << uint(min(2, int((y-.08)/.22)))
		quadrants |= 1 << uint(2*(2*row/s.height)+2*x/s.width)
	}
	count := len(rel[0])
	if seen == 0 || count < 24 || count*12 < seen || bands&(bands-1) == 0 || quadrants&(quadrants-1) == 0 || (mean.high()-mean.low())/float64(seen) > .55 {
		return rgb{}, rgb{}, 0, nil
	}
	var deviation float64
	for i := range rel {
		relative[i], absolute[i] = median(rel[i]), median(abs[i])
		for j, v := range rel[i] {
			rel[i][j] = math.Abs(v - relative[i])
		}
		deviation = max(deviation, median(rel[i]))
	}
	if err := ctx.Err(); err != nil {
		return rgb{}, rgb{}, 0, err
	}
	confidence = unit(.78 + .18*min(1, 3*float64(count)/float64(seen)) - .9*deviation)
	return relative, absolute, confidence, nil
}
