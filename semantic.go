package filters

import (
	"context"
	"fmt"
	"image"
	"math"
	"slices"
	"strings"
)

type ColorExpectation struct {
	Space  string // "linear_rgb" or "lab"
	Mean   [3]float64
	Spread [3]float64 // zero = unknown
}

type SemanticRegion struct {
	ClassName     string
	Mask          *image.Gray16
	Confidence    float64 // [0,1]
	ExpectedColor *ColorExpectation
	InstanceID    int // components sharing a class and InstanceID may share a profile
}

type SceneHints struct {
	IntentionalWarmLight bool
	Monochrome           bool
	LowKey               bool
}

type SemanticInput struct {
	Regions []SemanticRegion
	Scene   SceneHints
}

type SemanticRestorationConfig struct {
	Global            RestorationConfig
	Region            SemanticInput // validated against bounds; not stored by reference after construction
	MaxClassShare     float64       // [0,1], default .25 (per-class weight cap)
	MaxLocalDeviation float64       // log-gain bound, default .25; EV bound .6
	Protection        Protection
	Feather           FeatherConfig
	MaxLocalEV        float64
}

type SemanticRestoration struct{ config SemanticRestorationConfig }

var _ Filter = SemanticRestoration{}

// SemanticReport includes a manual plan suitable for direct replay with NewMaskedBlend.
type SemanticReport struct {
	Global     RestorationParameters
	Confidence float64
	Regions    []SemanticRegionReport
	Warnings   []string
	Plan       MaskedBlendConfig
}
type SemanticRegionReport struct {
	ClassName                       string
	InstanceID                      int
	Support                         int
	Confidence, Weight, Reliability float64
	MeanRGB, MeanLAB                [3]float64
	Luminance, Noise                float64
	Clipped                         [3]bool
	Rejection                       string
	Parameters                      RestorationParameters
}

func DefaultSemanticRestorationConfig() SemanticRestorationConfig {
	return SemanticRestorationConfig{Global: DefaultRestorationConfig(), MaxClassShare: .25, MaxLocalDeviation: .25, MaxLocalEV: .6, Feather: FeatherConfig{Method: FeatherGuided, ErodePixels: 1}}
}

func (c SemanticRestorationConfig) clone() SemanticRestorationConfig {
	c.Region.Regions = slices.Clone(c.Region.Regions)
	for i, r := range c.Region.Regions {
		c.Region.Regions[i].Mask = copyMask(r.Mask)
		if r.ExpectedColor != nil {
			e := *r.ExpectedColor
			c.Region.Regions[i].ExpectedColor = &e
		}
	}
	return c
}

func NewSemanticRestoration(values ...SemanticRestorationConfig) (SemanticRestoration, error) {
	defaults := DefaultSemanticRestorationConfig()
	c, err := configValue("SemanticRestoration", defaults, values)
	if err != nil {
		return SemanticRestoration{}, err
	}
	if err := validateProtection(c.Global.Protection); err != nil {
		return SemanticRestoration{}, err
	}
	if err := validateProtection(c.Protection); err != nil {
		return SemanticRestoration{}, err
	}
	if c.Global == (RestorationConfig{}) {
		c.Global = defaults.Global
	}
	if c.MaxClassShare == 0 && c.MaxLocalDeviation == 0 && c.MaxLocalEV == 0 {
		c.MaxClassShare, c.MaxLocalDeviation, c.MaxLocalEV = defaults.MaxClassShare, defaults.MaxLocalDeviation, defaults.MaxLocalEV
	}
	if !inRange(c.MaxClassShare, 0, 1) || !inRange(c.MaxLocalDeviation, 0, math.Log(4)) || !inRange(c.MaxLocalEV, 0, 5) {
		return SemanticRestoration{}, fmt.Errorf("invalid semantic limits")
	}
	if c.Global.Protection == ClipGamut {
		c.Protection = ClipGamut
	}
	c.Global.Protection = c.Protection
	g, err := NewRestoration(c.Global)
	if err != nil {
		return SemanticRestoration{}, err
	}
	blend, err := NewMaskedBlend(MaskedBlendConfig{Global: g, Feather: c.Feather, Protection: c.Protection})
	if err != nil {
		return SemanticRestoration{}, err
	}
	c.Feather = blend.config.Feather
	for i, r := range c.Region.Regions {
		if !validMask(r.Mask) || strings.TrimSpace(r.ClassName) == "" || !inRange(r.Confidence, 0, 1) {
			return SemanticRestoration{}, fmt.Errorf("invalid semantic region %d", i)
		}
		if e := r.ExpectedColor; e != nil {
			if e.Space != "linear_rgb" && e.Space != "lab" {
				return SemanticRestoration{}, fmt.Errorf("invalid color space for region %d", i)
			}
			for k, x := range e.Mean {
				lo, hi := 0., 1.
				if e.Space == "lab" {
					lo, hi = -128, 127
					if k == 0 {
						lo, hi = 0, 100
					}
				}
				if !inRange(x, lo, hi) || !finite(e.Spread[k]) || e.Spread[k] < 0 {
					return SemanticRestoration{}, fmt.Errorf("invalid expected color for region %d", i)
				}
			}
		}
	}
	return SemanticRestoration{c.clone()}, nil
}
func (f SemanticRestoration) Config() SemanticRestorationConfig { return f.config.clone() }

func (f SemanticRestoration) Estimate(ctx context.Context, src image.Image) (SemanticReport, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return SemanticReport{}, err
	}
	c := f.config
	base, err := NewRestoration(c.Global)
	if err != nil {
		return SemanticReport{}, err
	}
	for i, r := range c.Region.Regions {
		if r.Mask.Rect != b {
			return SemanticReport{}, fmt.Errorf("region %d (%s) mask bounds differ from source", i, r.ClassName)
		}
	}
	provisional, err := base.Estimate(ctx, src)
	if err != nil {
		return SemanticReport{}, err
	}
	report := SemanticReport{Global: provisional.Parameters, Confidence: provisional.Confidence, Warnings: provisional.Warnings}
	report.Plan = MaskedBlendConfig{Protection: c.Protection, Feather: c.Feather, MinConfidence: max(.5, c.Global.MinConfidence)}
	evidence := make([]regionEvidence, len(c.Region.Regions))
	report.Regions = make([]SemanticRegionReport, len(evidence))
	totals := make(map[string]float64)
	for i, r := range c.Region.Regions {
		warn := func(msg string) {
			report.Warnings = append(report.Warnings, fmt.Sprintf("region %d (%s): %s", i, r.ClassName, msg))
		}
		stats := &report.Regions[i]
		*stats = SemanticRegionReport{ClassName: r.ClassName, InstanceID: r.InstanceID, Confidence: r.Confidence, Reliability: 1}
		region, err := measureRegion(ctx, src, r, c, stats, report.Plan.MinConfidence, warn)
		if err != nil {
			return SemanticReport{}, err
		}
		if stats.Rejection != "" {
			warn(stats.Rejection)
			continue
		}
		evidence[i] = region
		totals[r.ClassName] += stats.Weight
	}
	if len(totals) == 0 {
		report.Warnings = append(report.Warnings, "no usable semantic regions; using global restoration")
	} else {
		// Bound each class against the prior even if all other evidence is rejected.
		prior := .75 + .25*provisional.ColorConfidence
		for i, s := range report.Regions {
			if s.Rejection != "" {
				continue
			}
			if c.MaxClassShare < 1 {
				cap := min(c.MaxClassShare, prior*c.MaxClassShare/(1-c.MaxClassShare))
				if totals[s.ClassName] > cap {
					report.Regions[i].Weight *= cap / totals[s.ClassName]
				}
			}
		}
		if c.Global.Mode == Auto {
			report.combine(c, evidence, prior)
		}
	}
	manual := c.Global
	manual.Mode = Manual
	manual.Manual = report.Global
	report.Plan.Global, err = NewRestoration(manual)
	if err != nil {
		return SemanticReport{}, err
	}
	var coverage []uint16
	if len(totals) > 0 && len(evidence) > 1 {
		coverage = make([]uint16, b.Dx()*b.Dy())
	}
	overlap := false
	for i, e := range evidence {
		s := &report.Regions[i]
		if s.Rejection != "" {
			continue
		}
		s.Parameters = report.local(c, evidence, i)
		manual.Manual = s.Parameters
		local, err := NewRestoration(manual)
		if err != nil {
			return SemanticReport{}, err
		}
		report.Plan.Layers = append(report.Plan.Layers, MaskedLayer{Name: s.ClassName, Mask: copyMask(e.mask), Filter: local, Confidence: c.Region.Regions[i].Confidence, Opacity: 1})
		if coverage != nil && !overlap {
			for j, v := range coverage {
				if j%b.Dx() == 0 && ctx.Err() != nil {
					return SemanticReport{}, ctx.Err()
				}
				w := e.mask.Gray16At(b.Min.X+j%b.Dx(), b.Min.Y+j/b.Dx()).Y
				if w > 65535-v {
					overlap = true
					report.Warnings = append(report.Warnings, "overlapping weights normalized")
					break
				}
				coverage[j] += w
			}
		}
	}
	return report, ctx.Err()
}

func (f SemanticRestoration) Apply(ctx context.Context, src image.Image) (Result, error) {
	r, err := f.Estimate(ctx, src)
	if err != nil {
		return Result{}, err
	}
	out, err := (MaskedBlend{r.Plan}).Apply(ctx, src)
	if err != nil {
		return Result{}, err
	}
	d := &out.Diagnostics
	d.Filter = "SemanticRestoration"
	d.Confidence = &r.Confidence
	for _, w := range r.Warnings {
		if !slices.Contains(d.Warnings, w) {
			d.Warnings = append(d.Warnings, w)
		}
	}
	// MaskedBlend compares to the global result. Here the reference is the source.

	d.Applied = false
	b := src.Bounds()
	for y := b.Min.Y; y < b.Max.Y && !d.Applied; y++ {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		for x := b.Min.X; x < b.Max.X; x++ {
			if straightAt(src, x, y) != out.Image.NRGBA64At(x, y) {
				d.Applied = true
				break
			}
		}
	}
	return out, nil
}
