package filters

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
)

// VignetteMode selects automatic estimation or an explicit optical profile.
type VignetteMode uint8

const (
	VignetteAuto VignetteMode = iota
	VignetteManual
	VignetteCalibrated
)

// VignetteProfile describes an elliptical gain model or a replacement RGB gain grid.
// The center is normalized to [0,1], rotation is clockwise in degrees, and aspect
// scales the minor-axis radius. Strength is nonnegative, Exponent is positive,
// and MaxGain is at least one.
type VignetteProfile struct {
	CenterX, CenterY            float64
	Aspect, Rotation            float64
	Strength, Exponent, MaxGain float64
	Grid                        *GainGrid
}

// GainGrid contains row-major linear RGB gains at equally spaced cell centers.
// The first and last cells extend to the image boundary.
type GainGrid struct {
	Width, Height int
	Values        [][3]float64
}

// VignetteConfig controls optical correction. AnalysisRegion limits estimation
// in absolute source coordinates. SampleSize bounds the longest sampled edge.
type VignetteConfig struct {
	Mode               VignetteMode
	Profile            VignetteProfile
	PreserveHighlights bool
	AnalysisRegion     image.Rectangle
	SampleSize         int
	MinConfidence      float64
}

// Vignette applies an optical gain profile in original source coordinates.
type Vignette struct{ config VignetteConfig }

// DefaultVignetteProfile returns an identity, centered circular profile.
func DefaultVignetteProfile() VignetteProfile {
	return VignetteProfile{CenterX: .5, CenterY: .5, Aspect: 1, Exponent: 2, MaxGain: 3}
}

// DefaultVignetteConfig estimates a conservative profile and protects highlights.
func DefaultVignetteConfig() VignetteConfig {
	return VignetteConfig{Mode: VignetteAuto, Profile: DefaultVignetteProfile(), PreserveHighlights: true, SampleSize: defaultSampleEdge, MinConfidence: .8}
}

// StandardVignetteConfig returns the manual centered profile at strength .5.
func StandardVignetteConfig() VignetteConfig {
	c := DefaultVignetteConfig()
	c.Mode, c.Profile.Strength = VignetteManual, .5
	return c
}

// NewVignette constructs an optical filter and copies any supplied gain grid.
func NewVignette(values ...VignetteConfig) (Vignette, error) {
	c, err := configValue("Vignette", DefaultVignetteConfig(), values)
	if err != nil {
		return Vignette{}, err
	}
	if c.Mode > VignetteCalibrated {
		return Vignette{}, fmt.Errorf("invalid vignette mode %d", c.Mode)
	}
	if err := validateProfile(c.Profile); err != nil {
		return Vignette{}, err
	}
	if c.Mode == VignetteAuto {
		if c.Profile.Grid != nil {
			return Vignette{}, fmt.Errorf("an explicit gain grid requires manual or calibrated mode")
		}
		o := VignetteEstimateOptions{MaxGain: c.Profile.MaxGain, SampleSize: c.SampleSize, AnalysisRegion: c.AnalysisRegion}
		if err := validateVignetteOptions(o); err != nil {
			return Vignette{}, err
		}
	}
	if err := field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return Vignette{}, err
	}
	c.Profile = cloneProfile(c.Profile)
	return Vignette{config: c}, nil
}

// Config returns an independent copy of the optical configuration and its grid.
func (f Vignette) Config() VignetteConfig {
	c := f.config
	c.Profile = cloneProfile(c.Profile)
	return c
}

func cloneProfile(p VignetteProfile) VignetteProfile {
	if p.Grid != nil {
		g := *p.Grid
		g.Values = slices.Clone(g.Values)
		p.Grid = &g
	}
	return p
}

func validateProfile(p VignetteProfile) error {
	if !finite(p.MaxGain) || p.MaxGain < 1 {
		return fmt.Errorf("maximum vignette gain must be finite and at least one")
	}
	if err := validateFinite(p.CenterX, p.CenterY, p.Aspect, p.Rotation, p.Exponent, p.Strength); err != nil {
		return err
	}
	if g := p.Grid; g != nil {
		if g.Width < 1 || g.Height < 1 || g.Width > len(g.Values)/g.Height || g.Width*g.Height != len(g.Values) {
			return fmt.Errorf("gain grid dimensions do not match its values")
		}
		for _, row := range g.Values {
			for _, v := range row {
				if !finite(v) || v <= 0 {
					return fmt.Errorf("gain grid values must be finite and positive")
				}
			}
		}
		return nil
	}
	if !inRange(p.CenterX, 0, 1) || !inRange(p.CenterY, 0, 1) || !inRange(p.Rotation, -180, 180) ||
		!finite(p.Aspect) || p.Aspect <= 0 || !finite(p.Exponent) || p.Exponent <= 0 || !finite(p.Strength) || p.Strength < 0 {
		return fmt.Errorf("invalid radial vignette profile")
	}
	return nil
}

// Apply corrects linear RGB while preserving source bounds and alpha.
func (f Vignette) Apply(ctx context.Context, src image.Image) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	c := f.config
	p := c.Profile
	d := Diagnostics{Filter: "Vignette"}
	if c.Mode == VignetteAuto {
		e, err := EstimateVignette(ctx, src, VignetteEstimateOptions{MaxGain: p.MaxGain, SampleSize: c.SampleSize, AnalysisRegion: c.AnalysisRegion})
		if err != nil {
			return Result{}, err
		}
		d.Confidence, d.Warnings = &e.Confidence, e.Warnings
		if e.Confidence < c.MinConfidence || e.Profile.Strength == 0 {
			if len(d.Warnings) == 0 {
				d.Warnings = []string{"vignette estimate is below the configured confidence"}
			}
			return skip(ctx, src, d)
		}
		p = e.Profile
	}
	if p.Grid == nil && (p.Strength == 0 || p.MaxGain == 1) {
		return skip(ctx, src, d)
	}
	model := newRadialModel(p, b.Dx(), b.Dy())
	policy := ClipGamut
	if c.PreserveHighlights {
		policy = ProtectGamut
	}
	return mapPixels(ctx, src, d, func(x, y int, channels rgb) rgb {
		u, v := (float64(x-b.Min.X)+.5)/float64(b.Dx()), (float64(y-b.Min.Y)+.5)/float64(b.Dy())
		if p.Grid != nil {
			return channels.withGains(p.Grid.gain(u, v, p.MaxGain), policy)
		}
		gain := model.gain(u, v)
		return channels.withGains(rgb{gain, gain, gain}, policy)
	})
}

func (g *GainGrid) gain(u, v, maximum float64) rgb {
	x, y := clamp(u*float64(g.Width)-.5, 0, float64(g.Width-1)), clamp(v*float64(g.Height)-.5, 0, float64(g.Height-1))
	i, j := int(x), int(y)
	right, bottom := min(i+1, g.Width-1), min(j+1, g.Height-1)
	fx, fy := x-float64(i), y-float64(j)
	a, b, c, d := g.Values[j*g.Width+i], g.Values[j*g.Width+right], g.Values[bottom*g.Width+i], g.Values[bottom*g.Width+right]
	var out rgb
	for k := range out {
		top := min(maximum, a[k])*(1-fx) + min(maximum, b[k])*fx
		below := min(maximum, c[k])*(1-fx) + min(maximum, d[k])*fx
		out[k] = min(maximum, top*(1-fy)+below*fy)
	}
	return out
}

type radialModel struct {
	profile                                         VignetteProfile
	width, height, sine, cosine, axisX, axisY, rmax float64
}

func newRadialModel(p VignetteProfile, w, h int) radialModel {
	scale := float64(max(w, h))
	m := radialModel{profile: p, width: float64(w) / scale, height: float64(h) / scale}
	m.sine, m.cosine = math.Sincos(p.Rotation * math.Pi / 180)
	// Normalize both axes together to keep even extreme valid aspect ratios finite.
	m.axisX, m.axisY = min(1, p.Aspect), min(1, 1/p.Aspect)
	x, y := .5/float64(w), .5/float64(h)
	for _, u := range [2]float64{x, 1 - x} {
		for _, v := range [2]float64{y, 1 - y} {
			m.rmax = max(m.rmax, m.distance(u, v))
		}
	}
	return m
}

func (m radialModel) distance(u, v float64) float64 {
	x, y := (u-m.profile.CenterX)*m.width, (v-m.profile.CenterY)*m.height
	return math.Hypot((m.cosine*x+m.sine*y)*m.axisX, (-m.sine*x+m.cosine*y)*m.axisY)
}

func (m radialModel) gain(u, v float64) float64 {
	if m.rmax == 0 {
		return 1
	}
	r := m.distance(u, v) / m.rmax
	return min(m.profile.MaxGain, 1+m.profile.Strength*math.Pow(r, m.profile.Exponent))
}
