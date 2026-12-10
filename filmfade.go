package filters

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
)

// FilmFadeConfig controls monotone channel stretches. Channel endpoints and quantiles
// are in [0,1]. MaxGain caps the slope increase in automatic mode.
type FilmFadeConfig struct {
	Mode                                                     Mode
	Black, White                                             [3]float64
	LowQuantile, HighQuantile, Blend, MaxGain, MinConfidence float64
	Protection                                               Protection
}

// FilmFade compensates for compressed channel ranges in digitized film.
type FilmFade struct{ config FilmFadeConfig }

// DefaultFilmFadeConfig estimates channel endpoints with a conservative blend.
func DefaultFilmFadeConfig() FilmFadeConfig {
	return FilmFadeConfig{Mode: Auto, White: [3]float64{1, 1, 1}, LowQuantile: .01, HighQuantile: .99, Blend: .4, MaxGain: 1.5, MinConfidence: .85}
}

// NewFilmFade constructs a manual or automatic channel-range correction.
func NewFilmFade(values ...FilmFadeConfig) (FilmFade, error) {
	c, err := configValue("FilmFade", DefaultFilmFadeConfig(), values)
	if err != nil {
		return FilmFade{}, err
	}
	if err := validateMode(c.Mode); err != nil {
		return FilmFade{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return FilmFade{}, err
	}
	if err := field("blend", c.Blend, 0, 1); err != nil {
		return FilmFade{}, err
	}
	if err := validateFinite(c.LowQuantile, c.HighQuantile, c.MaxGain, c.MinConfidence); err != nil {
		return FilmFade{}, err
	}
	for i := range c.Black {
		if err := validateFinite(c.Black[i], c.White[i]); err != nil {
			return FilmFade{}, fmt.Errorf("film channel %d: %w", i+1, err)
		}
	}
	if c.Mode == Auto {
		if err := endpoints(c.LowQuantile, c.HighQuantile); err != nil {
			return FilmFade{}, fmt.Errorf("film quantiles: %w", err)
		}
		if err := field("maximum automatic gain", c.MaxGain, 1, 4); err != nil {
			return FilmFade{}, err
		}
		if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
			return FilmFade{}, err
		}
	} else {
		for i := range c.Black {
			if err := endpoints(c.Black[i], c.White[i]); err != nil {
				return FilmFade{}, fmt.Errorf("film channel %d: %w", i+1, err)
			}
		}
	}
	return FilmFade{config: c}, nil
}

// Config returns the configured film-fade correction.
func (f FilmFade) Config() FilmFadeConfig { return f.config }

// Apply stretches linear channel ranges using explicit or estimated endpoints.
func (f FilmFade) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	d := Diagnostics{Filter: "FilmFade"}
	black, white := rgb(c.Black), rgb(c.White)
	if c.Mode == Auto {
		s, err := sampleImage(ctx, src, image.Rectangle{}, defaultSampleEdge)
		if err != nil {
			return Result{}, err
		}
		var values [3][]float64
		var neutral, colorful int
		for i, p := range s.pixels {
			if i&1023 == 0 {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
			}
			if p.alpha < .75 || p.high() >= .998 || p.luminance() < .01 {
				continue
			}
			for j, v := range p.rgb {
				values[j] = append(values[j], v)
			}
			chroma := (p.high() - p.low()) / max(p.high(), .05)
			if chroma < .2 {
				neutral++
			}
			if chroma > .035 {
				colorful++
			}
		}
		n := len(values[0])
		if n < 64 || neutral*9 < n || colorful*8 < n {
			return weakEstimate(ctx, src, d, 0, "insufficient color and neutral detail to estimate film fading")
		}
		var minSpan, difference float64
		minSpan = 1
		for i, v := range values {
			slices.Sort(v)
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			black[i], white[i] = quantile(c.LowQuantile, v), quantile(c.HighQuantile, v)
			minSpan = min(minSpan, white[i]-black[i])
			difference = max(difference, math.Abs(black[i]-(1-white[i])))
		}
		confidence := unit(.70 + .23*min(1, minSpan/.50) + .12*float64(neutral)/float64(n))
		if minSpan < .16 || confidence < c.MinConfidence || black.high()-black.low()+white.high()-white.low() < .045 ||
			difference > .72 || white.high() > .985 && white.low() < .40 {
			return weakEstimate(ctx, src, d, confidence, "channel ranges do not support a conservative film-fade correction")
		}
		d.Confidence = &confidence
	}
	if c.Blend == 0 || black == (rgb{}) && white == (rgb{1, 1, 1}) {
		return skip(ctx, src, d)
	}
	return mapPixels(ctx, src, d, func(_, _ int, p rgb) rgb {
		q := p
		for i, v := range p {
			blend := c.Blend
			if c.Mode == Auto {
				slope := (max(white[i], .985) - min(black[i], .015)) / (white[i] - black[i])
				if c.Protection == ClipGamut {
					slope = 1 / (white[i] - black[i])
				}
				if slope > 1 {
					blend = min(blend, (c.MaxGain-1)/(slope-1))
				}
			}
			target := stretched(v, black[i], white[i])
			if c.Protection == ClipGamut {
				target = unit((v - black[i]) / (white[i] - black[i]))
			}
			q[i] = v + blend*(target-v)
		}
		return q
	})
}
