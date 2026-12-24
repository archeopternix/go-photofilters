package filters

import (
	"context"
	"fmt"
	"image"
)

type RestorationPreset uint8

const (
	RestorationNatural RestorationPreset = iota // default
	RestorationConservative
	RestorationStrong
)

type RestorationConfig struct {
	Mode           Mode
	Preset         RestorationPreset
	Strength       float64         // [0,1], default 1
	MinConfidence  float64         // [0,1], default .65
	MaxColorGain   float64         // [1,4], default 2
	MaxExposureEV  float64         // [0,5], default 2
	MaxSampleEdge  int             // [1,1024], default 512 (defaultSampleEdge = 512)
	AnalysisRegion image.Rectangle // empty = full image; nonempty must intersect bounds
	ExcludeFrame   bool            // default true; uses DetectBlackFrame only when confident
	Protection     Protection      // default ProtectGamut
	Manual         RestorationParameters
}

type RestorationParameters struct {
	WhiteBalance WhiteBalanceConfig
	FilmFade     FilmFadeConfig
	ColorCast    ColorCastConfig
	Levels       AutoLevelsConfig
	Exposure     ExposureConfig
	Gamma        GammaConfig
	Shadows      ShadowsConfig
	Highlights   HighlightsConfig
	Vibrance     VibranceConfig
}

// RestorationReport confidence scores are heuristic and zero (unassessed) in Manual mode.
type RestorationReport struct {
	Parameters      RestorationParameters
	Region          image.Rectangle
	Confidence      float64 // heuristic aggregate
	ColorConfidence float64
	ToneConfidence  float64
	Before, After   Analysis // sampled; After = preview measurement
	Warnings        []string
}

type Restoration struct{ config RestorationConfig }

var _ Filter = Restoration{}

func DefaultRestorationConfig() RestorationConfig {
	return RestorationConfig{
		Mode: Auto, Strength: 1, MinConfidence: .65,
		MaxColorGain: 2, MaxExposureEV: 2, MaxSampleEdge: defaultSampleEdge,
		ExcludeFrame: true, Manual: DefaultRestorationParameters(),
	}
}
func DefaultRestorationParameters() RestorationParameters {
	p := RestorationParameters{
		WhiteBalance: DefaultWhiteBalanceConfig(),
		FilmFade:     DefaultFilmFadeConfig(),
		ColorCast:    DefaultColorCastConfig(),
		Levels:       DefaultAutoLevelsConfig(),
		Exposure:     DefaultExposureConfig(),
		Gamma:        DefaultGammaConfig(),
		Shadows:      DefaultShadowsConfig(),
		Highlights:   DefaultHighlightsConfig(),
		Vibrance:     DefaultVibranceConfig(),
	}
	p.WhiteBalance.Mode, p.FilmFade.Mode, p.ColorCast.Mode, p.Levels.Mode = Manual, Manual, Manual, Manual
	p.WhiteBalance.Blend, p.FilmFade.Blend, p.ColorCast.Blend, p.Levels.Blend = 1, 1, 1, 1
	return p
}

func NewRestoration(values ...RestorationConfig) (Restoration, error) {
	c, err := configValue("Restoration", DefaultRestorationConfig(), values)
	if err != nil {
		return Restoration{}, err
	}
	if c.Mode > Auto || c.Preset > RestorationStrong || c.Protection > ClipGamut ||
		!inRange(c.Strength, 0, 1) || !inRange(c.MinConfidence, 0, 1) ||
		!inRange(c.MaxColorGain, 1, 4) || !inRange(c.MaxExposureEV, 0, 5) ||
		c.MaxSampleEdge < 1 || c.MaxSampleEdge > 1024 {
		return Restoration{}, fmt.Errorf("invalid restoration mode, preset, protection or limits")
	}
	if c.AnalysisRegion != (image.Rectangle{}) && c.AnalysisRegion.Empty() {
		return Restoration{}, fmt.Errorf("empty analysis region")
	}
	p := c.Manual
	if p.WhiteBalance.Mode != Manual || p.FilmFade.Mode != Manual || p.ColorCast.Mode != Manual ||
		p.Levels.Mode != Manual || p.Exposure.Mode != Manual ||
		p.Shadows.Mode != Manual || p.Highlights.Mode != Manual {
		return Restoration{}, fmt.Errorf("restoration requires explicit manual stage settings")
	}
	if _, err := p.stages(); err != nil {
		return Restoration{}, err
	}
	return Restoration{c}, nil
}

func (f Restoration) Config() RestorationConfig { return f.config }

// Validate even inactive stages. Skip identities to avoid redundant image copies.
func (p RestorationParameters) stages() ([]Filter, error) {
	var stages []Filter
	one := [3]float64{1, 1, 1}
	balance, err := NewWhiteBalance(p.WhiteBalance)
	if err != nil {
		return nil, fmt.Errorf("WhiteBalance: %w", err)
	}
	if p.WhiteBalance.Blend > 0 && p.WhiteBalance.Gains != one {
		stages = append(stages, balance)
	}
	fade, err := NewFilmFade(p.FilmFade)
	if err != nil {
		return nil, fmt.Errorf("FilmFade: %w", err)
	}
	if p.FilmFade.Blend > 0 && (p.FilmFade.Black != [3]float64{} || p.FilmFade.White != one) {
		stages = append(stages, fade)
	}
	cast, err := NewColorCast(p.ColorCast)
	if err != nil {
		return nil, fmt.Errorf("ColorCast: %w", err)
	}
	if p.ColorCast.Blend > 0 && (p.ColorCast.Gains != one || p.ColorCast.Offsets != [3]float64{}) {
		stages = append(stages, cast)
	}
	levels, err := NewAutoLevels(p.Levels)
	if err != nil {
		return nil, fmt.Errorf("Levels: %w", err)
	}
	if p.Levels.Blend > 0 && (p.Levels.Black != 0 || p.Levels.White != 1) {
		stages = append(stages, levels)
	}
	exposure, err := NewExposure(p.Exposure)
	if err != nil {
		return nil, fmt.Errorf("Exposure: %w", err)
	}
	if p.Exposure.EV != 0 {
		stages = append(stages, exposure)
	}
	gamma, err := NewGamma(p.Gamma)
	if err != nil {
		return nil, fmt.Errorf("Gamma: %w", err)
	}
	if p.Gamma.Gamma != 1 {
		stages = append(stages, gamma)
	}
	shadows, err := NewShadows(p.Shadows)
	if err != nil {
		return nil, fmt.Errorf("Shadows: %w", err)
	}
	if p.Shadows.Amount != 0 {
		stages = append(stages, shadows)
	}
	highlights, err := NewHighlights(p.Highlights)
	if err != nil {
		return nil, fmt.Errorf("Highlights: %w", err)
	}
	if p.Highlights.Amount != 0 {
		stages = append(stages, highlights)
	}
	vibrance, err := NewVibrance(p.Vibrance)
	if err != nil {
		return nil, fmt.Errorf("Vibrance: %w", err)
	}
	if p.Vibrance.Amount != 0 {
		stages = append(stages, vibrance)
	}
	return stages, nil
}

// Estimate returns an explicit plan for replay with the same Strength and Protection.
func (f Restoration) Estimate(ctx context.Context, src image.Image) (RestorationReport, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return RestorationReport{}, err
	}
	c := f.config
	region, err := regionWithin(b, c.AnalysisRegion)
	if err != nil {
		return RestorationReport{}, err
	}
	r := RestorationReport{Region: region, Parameters: DefaultRestorationParameters()}
	if c.Mode == Manual {
		r.Parameters = c.Manual
	}
	if c.Strength == 0 {
		return r, nil
	}
	if c.Mode == Auto && c.ExcludeFrame && c.AnalysisRegion.Empty() {
		frame, err := DetectBlackFrame(ctx, src)
		if err != nil {
			return RestorationReport{}, err
		}
		if frame.Confidence >= max(c.MinConfidence, DefaultBlackFrameConfig().MinConfidence) && !frame.Rect.Empty() {
			r.Region = frame.Rect
		} else {
			r.Warnings = append(r.Warnings, "Ambiguous frame, using full image")
		}
	}
	s, err := sampleImage(ctx, src, r.Region, c.MaxSampleEdge)
	if err != nil {
		return RestorationReport{}, err
	}
	preview := image.NewNRGBA64(image.Rect(0, 0, s.width, s.height))
	for i, p := range s.pixels {
		if i%1024 == 0 && ctx.Err() != nil {
			return RestorationReport{}, ctx.Err()
		}
		preview.SetNRGBA64(i%s.width, i/s.width, p.encodedExact())
	}
	opts := AnalysisOptions{MaxEdge: c.MaxSampleEdge}
	r.Before, err = Analyze(ctx, preview, opts)
	if err != nil {
		return RestorationReport{}, err
	}
	r.Before.Region = r.Region
	r.After = r.Before
	if c.Mode == Auto {
		if err = f.optimize(ctx, preview, &r); err != nil {
			return RestorationReport{}, err
		}
	} else {
		out, err := f.render(ctx, preview, r.Parameters)
		if err != nil {
			return RestorationReport{}, err
		}
		r.After, err = Analyze(ctx, out.Image, opts)
		if err != nil {
			return RestorationReport{}, err
		}
		r.After.Region = r.Region
	}
	return r, ctx.Err()
}

// Apply renders the configured plan without modifying the source or retaining results.
func (f Restoration) Apply(ctx context.Context, src image.Image) (Result, error) {
	c := f.config
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	if _, err = regionWithin(b, c.AnalysisRegion); err != nil {
		return Result{}, err
	}
	if c.Strength == 0 {
		return copyRegion(ctx, src, b, b.Min, Diagnostics{Filter: "Restoration"})
	}
	if c.Mode == Manual {
		return f.render(ctx, src, c.Manual)
	}
	r, err := f.Estimate(ctx, src)
	if err != nil {
		return Result{}, err
	}
	out, err := f.render(ctx, src, r.Parameters)
	if err != nil {
		return Result{}, err
	}
	out.Diagnostics.Confidence = &r.Confidence
	out.Diagnostics.Warnings = r.Warnings
	return out, nil
}

func (f Restoration) render(ctx context.Context, src image.Image, p RestorationParameters) (Result, error) {
	p.WhiteBalance.Protection = f.config.Protection
	p.FilmFade.Protection = f.config.Protection
	p.ColorCast.Protection = f.config.Protection
	p.Levels.Protection = f.config.Protection
	p.Exposure.Protection = f.config.Protection
	p.Gamma.Protection = f.config.Protection
	p.Shadows.Protection = f.config.Protection
	p.Highlights.Protection = f.config.Protection
	p.Vibrance.Protection = f.config.Protection
	stages, err := p.stages()
	if err != nil {
		return Result{}, err
	}
	d := Diagnostics{Filter: "Restoration"}
	b := src.Bounds()
	if len(stages) == 0 {
		return copyRegion(ctx, src, b, b.Min, d)
	}
	var dst *image.NRGBA64
	input := src
	for _, stage := range stages {
		out, err := stage.Apply(ctx, input)
		if err != nil {
			return Result{}, err
		}
		dst = out.Image
		input = dst
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			a, z := straightAt(src, x, y), dst.NRGBA64At(x, y)
			if a.A == 0 {
				z = a
			} else if t := f.config.Strength; t < 1 && a != z {
				u, v := linear(a), linear(z)
				for i := range u.rgb {
					u.rgb[i] += t * (v.rgb[i] - u.rgb[i])
				}
				z = u.encodedExact()
			}
			z.A = a.A
			dst.SetNRGBA64(x, y, z)
			d.Applied = d.Applied || a != z
		}
	}
	return finish(ctx, dst, d)
}
