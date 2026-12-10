package filters

import (
	"context"
	"fmt"
	"image"
	"math"
)

func tone(ctx context.Context, src image.Image, d Diagnostics, policy Protection, identity bool, curve func(float64) float64) (Result, error) {
	if identity {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		return p.withLuminance(curve(p.luminance()), policy)
	})
}

func weakEstimate(ctx context.Context, src image.Image, d Diagnostics, confidence float64, warning string) (Result, error) {
	d.Confidence = &confidence
	d.Warnings = []string{warning}
	return skip(ctx, src, d)
}

func endpoints(black, white float64) error {
	if !inRange(black, 0, 1) || !inRange(white, 0, 1) || white-black < 1e-6 {
		return fmt.Errorf("endpoints must be in [0,1] with white at least 0.000001 above black")
	}
	return nil
}

// Keep some range outside the chosen endpoints so isolated extremes retain detail.
func stretched(y, black, white float64) float64 {
	if black == 0 && white == 1 {
		return y
	}
	lo, hi := min(black, .015), max(white, .985)
	middle := (hi - lo) / (white - black)
	value := middle * y
	if black > 0 {
		toe := lo / black
		value = toe*y + (middle-toe)*softRamp(y-black, min(.015, black/2, (white-black)/3))
	}
	if white < 1 {
		shoulder := (1 - hi) / (1 - white)
		value += (shoulder - middle) * softRamp(y-white, min(.015, (1-white)/2, (white-black)/3))
	}
	return unit(value)
}

func softRamp(x, width float64) float64 {
	if x <= -width {
		return 0
	}
	if x >= width {
		return x
	}
	return (x + width) * (x + width) / (4 * width)
}

// AutoLevelsConfig controls a linear-luminance endpoint stretch. Manual endpoints and
// automatic quantiles are normalized to [0,1]. MinSpan is a positive luminance span.
type AutoLevelsConfig struct {
	Mode                                         Mode
	BlackQuantile, WhiteQuantile, Blend, MinSpan float64
	Black, White                                 float64
	Protection                                   Protection
}

// AutoLevels stretches luminance while keeping channels in gamut.
type AutoLevels struct{ config AutoLevelsConfig }

// DefaultAutoLevelsConfig selects the robust .5th and 99.5th luminance percentiles.
func DefaultAutoLevelsConfig() AutoLevelsConfig {
	return AutoLevelsConfig{Mode: Auto, BlackQuantile: .005, WhiteQuantile: .995, Blend: .7, MinSpan: .05, White: 1}
}

// NewAutoLevels constructs a autolevels filter with the supplied or default configuration.
func NewAutoLevels(values ...AutoLevelsConfig) (AutoLevels, error) {
	c, err := configValue("AutoLevels", DefaultAutoLevelsConfig(), values)
	if err != nil {
		return AutoLevels{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return AutoLevels{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return AutoLevels{}, err
	}
	if err := field("blend", c.Blend, 0, 1); err != nil {
		return AutoLevels{}, err
	}
	if err := validateFinite(c.Black, c.White, c.BlackQuantile, c.WhiteQuantile, c.MinSpan); err != nil {
		return AutoLevels{}, err
	}
	if c.Mode == Auto {
		if err := endpoints(c.BlackQuantile, c.WhiteQuantile); err != nil {
			return AutoLevels{}, fmt.Errorf("levels quantiles: %w", err)
		}
		if !inRange(c.MinSpan, 1e-6, 1) {
			return AutoLevels{}, fmt.Errorf("minimum level span must be in [0.000001,1]")
		}
	} else if err := endpoints(c.Black, c.White); err != nil {
		return AutoLevels{}, err
	}
	return AutoLevels{config: c}, nil
}

// Config returns the autolevels configuration.
func (f AutoLevels) Config() AutoLevelsConfig { return f.config }

// Apply stretches luminance while keeping channels in gamut.
func (f AutoLevels) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "AutoLevels"}
	black, white := c.Black, c.White
	if c.Mode == Auto {
		v, err := sampledLuminance(ctx, src)
		if err != nil {
			return Result{}, err
		}
		if len(v) < 32 {
			return weakEstimate(ctx, src, d, 0, "insufficient unclipped samples for levels")
		}
		black, white = quantile(c.BlackQuantile, v), quantile(c.WhiteQuantile, v)
		if white-black < c.MinSpan || black < .015 && white > .92 {
			return weakEstimate(ctx, src, d, 0, "insufficient evidence for a level stretch")
		}
		confidence := unit(.65 + (white-black)*.5)
		d.Confidence = &confidence
	}
	return tone(ctx, src, d, c.Protection, c.Blend == 0, func(y float64) float64 {
		return y + c.Blend*(stretched(y, black, white)-y)
	})
}

// ExposureConfig describes EV in [-5,5] and optional automatic midtone targeting.
// MaxAutoEV is in (0,5]. TargetMidtone and MinConfidence are normalized.
type ExposureConfig struct {
	Mode                                        Mode
	EV, TargetMidtone, MaxAutoEV, MinConfidence float64
	Protection                                  Protection
}

// Exposure adjusts linear exposure with a highlight shoulder when protection is enabled.
type Exposure struct{ config ExposureConfig }

// DefaultExposureConfig selects zero EV and optional automatic targeting at .18.
func DefaultExposureConfig() ExposureConfig {
	return ExposureConfig{TargetMidtone: .18, MaxAutoEV: 1, MinConfidence: .8}
}

// NewExposure constructs a exposure filter with the supplied or default configuration.
func NewExposure(values ...ExposureConfig) (Exposure, error) {
	c, err := configValue("Exposure", DefaultExposureConfig(), values)
	if err != nil {
		return Exposure{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Exposure{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Exposure{}, err
	}
	if err := field("EV", c.EV, -5, 5); err != nil {
		return Exposure{}, err
	}
	if err := validateFinite(c.TargetMidtone, c.MaxAutoEV, c.MinConfidence); err != nil {
		return Exposure{}, err
	}
	if c.Mode == Auto {
		if !inRange(c.TargetMidtone, .001, .999) || !inRange(c.MaxAutoEV, .001, 5) {
			return Exposure{}, fmt.Errorf("invalid automatic exposure target or EV limit")
		}
		if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
			return Exposure{}, err
		}
	}
	return Exposure{config: c}, nil
}

// Config returns the exposure configuration.
func (f Exposure) Config() ExposureConfig { return f.config }

// Apply adjusts linear exposure with a highlight shoulder when protection is enabled.
func (f Exposure) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Exposure"}
	ev := c.EV
	if c.Mode == Auto {
		v, err := sampledLuminance(ctx, src)
		if err != nil {
			return Result{}, err
		}
		if len(v) < 32 {
			return weakEstimate(ctx, src, d, 0, "insufficient midtone samples")
		}
		span := quantile(.9, v) - quantile(.1, v)
		mid := quantile(.5, v)
		confidence := unit(.62 + span)
		if confidence < c.MinConfidence || mid < .035 || mid > .7 {
			return weakEstimate(ctx, src, d, confidence, "ambiguous exposure evidence")
		}
		d.Confidence = &confidence
		ev = clamp(math.Log2(c.TargetMidtone/mid), -c.MaxAutoEV, c.MaxAutoEV)
		if math.Abs(ev) < .12 {
			ev = 0
		}
	}
	gain := math.Exp2(ev)
	return tone(ctx, src, d, c.Protection, ev == 0, func(y float64) float64 {
		knee := .65 / gain
		if c.Protection == ProtectGamut && gain > 1 && y > knee {
			t := (y - knee) / (1 - knee)
			return .65 + .35*t/(t+(1-t)*.35/(gain*(1-knee)))
		}
		return y * gain
	})
}

// ContrastConfig describes contrast in [-1,1] around a linear luminance pivot in (0,1).
type ContrastConfig struct {
	Mode                         Mode
	Amount, Pivot, MinConfidence float64
	Protection                   Protection
}

// Contrast remaps luminance monotonically around the configured pivot.
type Contrast struct{ config ContrastConfig }

// DefaultContrastConfig selects a neutral contrast adjustment around .18.
func DefaultContrastConfig() ContrastConfig { return ContrastConfig{Pivot: .18, MinConfidence: .8} }

// NewContrast constructs a contrast filter with the supplied or default configuration.
func NewContrast(values ...ContrastConfig) (Contrast, error) {
	c, err := configValue("Contrast", DefaultContrastConfig(), values)
	if err != nil {
		return Contrast{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Contrast{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Contrast{}, err
	}
	if err := field("amount", c.Amount, -1, 1); err != nil {
		return Contrast{}, err
	}
	if !inRange(c.Pivot, .001, .999) {
		return Contrast{}, fmt.Errorf("pivot must be in [.001,.999]")
	}
	if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return Contrast{}, err
	}
	return Contrast{config: c}, nil
}

// Config returns the contrast configuration.
func (f Contrast) Config() ContrastConfig { return f.config }

// Apply remaps luminance monotonically around the configured pivot.
func (f Contrast) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Contrast"}
	amount := c.Amount
	if c.Mode == Auto {
		v, err := sampledLuminance(ctx, src)
		if err != nil {
			return Result{}, err
		}
		if len(v) < 32 {
			return weakEstimate(ctx, src, d, 0, "insufficient samples for contrast")
		}
		span := quantile(.95, v) - quantile(.05, v)
		confidence := unit(.72 + min(span, .4))
		if confidence < c.MinConfidence || span >= .65 {
			return weakEstimate(ctx, src, d, confidence, "insufficient evidence for additional contrast")
		}
		d.Confidence = &confidence
		amount = .35 * (.65 - span) / .65
	}
	return tone(ctx, src, d, c.Protection, amount == 0, func(y float64) float64 {
		power := math.Exp2(amount)
		if y <= c.Pivot {
			return c.Pivot * math.Pow(y/c.Pivot, power)
		}
		return 1 - (1-c.Pivot)*math.Pow((1-y)/(1-c.Pivot), power)
	})
}

// GammaConfig describes creative gamma in [.2,5]. Values above one lift midtones.
type GammaConfig struct {
	Gamma      float64
	Protection Protection
}

// Gamma applies creative gamma to normalized linear luminance.
type Gamma struct{ config GammaConfig }

// DefaultGammaConfig selects an identity curve.
func DefaultGammaConfig() GammaConfig { return GammaConfig{Gamma: 1} }

// NewGamma constructs a gamma filter with the supplied or default configuration.
func NewGamma(values ...GammaConfig) (Gamma, error) {
	c, err := configValue("Gamma", DefaultGammaConfig(), values)
	if err != nil {
		return Gamma{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Gamma{}, err
	}
	if err := field("gamma", c.Gamma, .2, 5); err != nil {
		return Gamma{}, err
	}
	return Gamma{config: c}, nil
}

// Config returns the gamma configuration.
func (f Gamma) Config() GammaConfig { return f.config }

// Apply applies creative gamma to normalized linear luminance.
func (f Gamma) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Gamma"}
	return tone(ctx, src, d, c.Protection, c.Gamma == 1, func(y float64) float64 {
		return math.Pow(unit(y), 1/c.Gamma)
	})
}

// ShadowsConfig selects a normalized amount in [0,1] and a linear-luminance
// threshold in (0,1). MaxAutoAmount caps the automatic correction.
type ShadowsConfig struct {
	Mode                                            Mode
	Amount, Threshold, MaxAutoAmount, MinConfidence float64
	Protection                                      Protection
}

// Shadows lifts existing shadow detail only within the configured luminance range.
type Shadows struct{ config ShadowsConfig }

// DefaultShadowsConfig selects zero shadow lift.
func DefaultShadowsConfig() ShadowsConfig {
	return ShadowsConfig{Threshold: .25, MaxAutoAmount: .3, MinConfidence: .8}
}

// NewShadows constructs a shadows filter with the supplied or default configuration.
func NewShadows(values ...ShadowsConfig) (Shadows, error) {
	c, err := configValue("Shadows", DefaultShadowsConfig(), values)
	if err != nil {
		return Shadows{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Shadows{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Shadows{}, err
	}
	if !inRange(c.Threshold, .001, .999) {
		return Shadows{}, fmt.Errorf("threshold must be in [.001,.999]")
	}
	if err := field("amount", c.Amount, 0, 1); err != nil {
		return Shadows{}, err
	}
	if err := field("maximum automatic amount", c.MaxAutoAmount, 0, 1); err != nil {
		return Shadows{}, err
	}
	if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return Shadows{}, err
	}
	return Shadows{config: c}, nil
}

// Config returns the shadows configuration.
func (f Shadows) Config() ShadowsConfig { return f.config }

// Apply lifts existing shadow detail only within the configured luminance range.
func (f Shadows) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Shadows"}
	amount := c.Amount
	if c.Mode == Auto {
		v, err := sampledLuminance(ctx, src)
		if err != nil {
			return Result{}, err
		}
		if len(v) < 32 {
			return weakEstimate(ctx, src, d, 0, "insufficient detail for shadows")
		}
		end, inner := quantile(.05, v), quantile(.30, v)
		span := inner - end
		pressure := unit(1 - inner/c.Threshold)
		usable := end > .008 && span > .014
		confidence := unit(.70 + 3*span + .20*pressure)
		if !usable || pressure < .12 || confidence < c.MinConfidence {
			return weakEstimate(ctx, src, d, confidence, "insufficient evidence of compressed shadows")
		}
		d.Confidence = &confidence
		amount = c.MaxAutoAmount * pressure
	}
	return tone(ctx, src, d, c.Protection, amount == 0, func(y float64) float64 {
		if y >= c.Threshold {
			return y
		}
		weight := 1 - y/c.Threshold
		return y + amount*y*weight*weight
	})
}

// HighlightsConfig selects a normalized amount in [0,1] and a linear-luminance
// threshold in (0,1). MaxAutoAmount caps the automatic correction.
type HighlightsConfig struct {
	Mode                                            Mode
	Amount, Threshold, MaxAutoAmount, MinConfidence float64
	Protection                                      Protection
}

// Highlights compresses existing highlight detail only within the configured luminance range.
type Highlights struct{ config HighlightsConfig }

// DefaultHighlightsConfig selects zero highlight compression.
func DefaultHighlightsConfig() HighlightsConfig {
	return HighlightsConfig{Threshold: .70, MaxAutoAmount: .3, MinConfidence: .8}
}

// NewHighlights constructs a highlights filter with the supplied or default configuration.
func NewHighlights(values ...HighlightsConfig) (Highlights, error) {
	c, err := configValue("Highlights", DefaultHighlightsConfig(), values)
	if err != nil {
		return Highlights{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Highlights{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return Highlights{}, err
	}
	if !inRange(c.Threshold, .001, .999) {
		return Highlights{}, fmt.Errorf("threshold must be in [.001,.999]")
	}
	if err := field("amount", c.Amount, 0, 1); err != nil {
		return Highlights{}, err
	}
	if err := field("maximum automatic amount", c.MaxAutoAmount, 0, 1); err != nil {
		return Highlights{}, err
	}
	if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return Highlights{}, err
	}
	return Highlights{config: c}, nil
}

// Config returns the highlights configuration.
func (f Highlights) Config() HighlightsConfig { return f.config }

// Apply compresses existing highlight detail only within the configured luminance range.
func (f Highlights) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Highlights"}
	amount := c.Amount
	if c.Mode == Auto {
		v, err := sampledLuminance(ctx, src)
		if err != nil {
			return Result{}, err
		}
		if len(v) < 32 {
			return weakEstimate(ctx, src, d, 0, "insufficient detail for highlights")
		}
		inner, end := quantile(.70, v), quantile(.95, v)
		span := end - inner
		pressure := unit((inner - c.Threshold) / (1 - c.Threshold))
		usable := end < .985 && span > .014
		confidence := unit(.70 + 3*span + .20*pressure)
		if !usable || pressure < .12 || confidence < c.MinConfidence {
			return weakEstimate(ctx, src, d, confidence, "insufficient evidence of compressed highlights")
		}
		d.Confidence = &confidence
		amount = c.MaxAutoAmount * pressure
	}
	return tone(ctx, src, d, c.Protection, amount == 0, func(y float64) float64 {
		if y <= c.Threshold {
			return y
		}
		t := (y - c.Threshold) / (1 - c.Threshold)
		return y - amount*(1-c.Threshold)*t*t*(1-.5*t)
	})
}
