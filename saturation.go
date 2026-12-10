package filters

import (
	"context"
	"image"
)

// SaturationConfig controls chroma strength in [-1,1]. Zero preserves the source.
type SaturationConfig struct {
	Amount     float64
	Protection Protection
}

// Saturation changes chroma around Rec.709 luminance.
type Saturation struct{ config SaturationConfig }

// DefaultSaturationConfig selects a neutral adjustment with gamut protection.
func DefaultSaturationConfig() SaturationConfig { return SaturationConfig{} }

// NewSaturation constructs a saturation filter.
func NewSaturation(values ...SaturationConfig) (Saturation, error) {
	c, err := configValue("Saturation", DefaultSaturationConfig(), values)
	if err != nil {
		return Saturation{}, err
	}
	if err := field("amount", c.Amount, -1, 1); err != nil {
		return Saturation{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Saturation{}, err
	}
	return Saturation{config: c}, nil
}

// Config returns the configured chroma adjustment.
func (f Saturation) Config() SaturationConfig { return f.config }

// Apply scales chroma uniformly.
func (f Saturation) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Saturation"}
	if c.Amount == 0 {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		factor := 1 + c.Amount
		return p.adjustChroma(p.luminance(), factor, c.Protection)
	})
}

// VibranceConfig controls chroma strength in [-1,1]. Zero preserves the source.
type VibranceConfig struct {
	Amount     float64
	Protection Protection
}

// Vibrance changes chroma around Rec.709 luminance.
type Vibrance struct{ config VibranceConfig }

// DefaultVibranceConfig selects a neutral adjustment with gamut protection.
func DefaultVibranceConfig() VibranceConfig { return VibranceConfig{} }

// NewVibrance constructs a vibrance filter.
func NewVibrance(values ...VibranceConfig) (Vibrance, error) {
	c, err := configValue("Vibrance", DefaultVibranceConfig(), values)
	if err != nil {
		return Vibrance{}, err
	}
	if err := field("amount", c.Amount, -1, 1); err != nil {
		return Vibrance{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return Vibrance{}, err
	}
	return Vibrance{config: c}, nil
}

// Config returns the configured chroma adjustment.
func (f Vibrance) Config() VibranceConfig { return f.config }

// Apply weights the chroma adjustment toward less saturated pixels.
func (f Vibrance) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "Vibrance"}
	if c.Amount == 0 {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		weight := 1 - (p.high()-p.low())/max(p.high(), .015)
		factor := 1 + c.Amount*unit(weight)
		return p.adjustChroma(p.luminance(), factor, c.Protection)
	})
}
