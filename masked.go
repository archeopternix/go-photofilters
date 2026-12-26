package filters

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"reflect"
	"slices"
)

type MaskedLayer struct {
	Name                string
	Mask                *image.Gray16
	Filter              Filter
	Confidence, Opacity float64
}

type FeatherMethod uint8

const (
	FeatherNone FeatherMethod = iota
	FeatherGaussian
	FeatherDistance
	FeatherGuided
)

type FeatherConfig struct {
	Method                   FeatherMethod
	WidthFraction            float64 // Full transition width relative to the shorter side.
	Radius                   int
	Epsilon                  float64
	ErodePixels, ClosePixels int
}
type MaskedBlendConfig struct {
	Global        Filter
	Layers        []MaskedLayer
	Feather       FeatherConfig
	Protection    Protection
	MinConfidence float64
}

// MaskedBlend applies a global filter and optional masked layer filters to one
// image and combines the results per pixel in linear RGB.
//
// Each MaskedLayer requires an *image.Gray16 mask with the source bounds.
// Zero excludes a pixel and 65535 gives full coverage. The layer weight is
// coverage times Opacity, clamped to [0,1]. If the weights sum to more than
// one, they are normalized and the global filter receives zero weight.
// Otherwise the global filter receives the remaining weight.
//
// Layers below MinConfidence are skipped and reported in Diagnostics.
// Confidence never scales the weights.
//
// NewMaskedBlend accepts only supported pixel-value filters for Global and
// layers. It rejects geometry operations such as Crop, Rotate, Flip,
// Straighten and DetectBlackFrame. Apply rejects mismatched mask bounds
// without resizing masks.
//
// Apply leaves the source unchanged and returns an independently owned
// *image.NRGBA64 with Diagnostics describing skipped layers, normalization
// and warnings.
type MaskedBlend struct{ config MaskedBlendConfig }

// Snapshot pointers so changes through a caller's filter cannot alter a blend.
func maskFilter(f Filter, single bool) (Filter, error) {
	v := reflect.ValueOf(f)
	if v.Kind() == reflect.Pointer && !v.IsNil() {
		f, _ = v.Elem().Interface().(Filter)
	}
	switch f.(type) {
	case Sharpen, Vignette:
		if single {
			return f, nil
		}
	case WhiteBalance, ColorCast, FilmFade, AutoLevels, Exposure, Gamma, Contrast, Shadows, Highlights, Saturation, Vibrance, Restoration,
		ToneCurve, ToneEnds, HSL, CreativeVignette, Grain, Presence, NoiseReduction, ResidualLAB, ChromaDenoise, CLAHE:
		return f, nil
	}
	return nil, fmt.Errorf("unsupported masked filter %T", f)
}

func validMask(m *image.Gray16) bool {
	if m == nil || m.Rect.Empty() {
		return false
	}
	w, h := m.Rect.Dx(), m.Rect.Dy()
	return w > 0 && h > 0 && w <= len(m.Pix)/2 && m.Stride >= 2*w && h-1 <= (len(m.Pix)-2*w)/m.Stride
}

func copyMask(src *image.Gray16) *image.Gray16 {
	m := image.NewGray16(src.Rect)
	draw.Draw(m, m.Rect, src, m.Rect.Min, draw.Src)
	return m
}

func (c MaskedBlendConfig) clone() MaskedBlendConfig {
	c.Layers = slices.Clone(c.Layers)
	for i, l := range c.Layers {
		c.Layers[i].Mask = copyMask(l.Mask)
	}
	return c
}
func NewMaskedBlend(values ...MaskedBlendConfig) (MaskedBlend, error) {
	if len(values) != 1 {
		return MaskedBlend{}, fmt.Errorf("MaskedBlend requires one configuration")
	}
	c := values[0]
	var err error
	if c.Global, err = maskFilter(c.Global, false); err != nil {
		return MaskedBlend{}, err
	}
	if err = validateProtection(c.Protection); err != nil {
		return MaskedBlend{}, err
	}
	if c.MinConfidence == 0 {
		c.MinConfidence = .5
	}
	if err = field("minimum confidence", c.MinConfidence, 0, 1); err != nil {
		return MaskedBlend{}, err
	}
	f := &c.Feather
	if f.WidthFraction == 0 {
		f.WidthFraction = .35
	}
	if f.Radius == 0 {
		f.Radius = 8
	}
	if f.Epsilon == 0 {
		f.Epsilon = .001
	}
	if f.Method > FeatherGuided || !inRange(f.WidthFraction, 0, 1) || f.Radius < 1 || f.Radius > 64 || !(f.Epsilon > 0 && f.Epsilon <= 1) || f.ClosePixels < 0 || f.ClosePixels > 16 || f.ErodePixels < 0 || f.ErodePixels > 32 {
		return MaskedBlend{}, fmt.Errorf("invalid feather settings")
	}
	c.Layers = slices.Clone(c.Layers)
	for i := range c.Layers {
		l := &c.Layers[i]
		if l.Filter, err = maskFilter(l.Filter, false); err != nil {
			return MaskedBlend{}, fmt.Errorf("layer %d: %w", i, err)
		}
		m := l.Mask
		if !validMask(m) {
			return MaskedBlend{}, fmt.Errorf("invalid mask for layer %d", i)
		}
		if !inRange(l.Confidence, 0, 1) || !inRange(l.Opacity, 0, 1) {
			return MaskedBlend{}, fmt.Errorf("invalid weights for layer %d", i)
		}
	}
	return MaskedBlend{c.clone()}, nil
}
func (f MaskedBlend) Config() MaskedBlendConfig { return f.config.clone() }

// pointSource lets a filter estimate once on the entire source and supply
// its point transform to the band renderer without allocating a layer image.
type pointSource struct {
	image.Image
	transform func(int, int, rgb) rgb
}

func maskedRender(ctx context.Context, f Filter, src image.Image) (*image.NRGBA64, error) {
	r, err := f.Apply(ctx, src)
	if err != nil {
		return nil, err
	}
	if r.Image == nil || r.Image.Rect != src.Bounds() || r.Diagnostics.Crop != nil || r.Diagnostics.AngleDegrees != nil {
		return nil, fmt.Errorf("masked filter changed geometry")
	}
	return r.Image, nil
}

type maskRegion struct {
	image.Image
	rect image.Rectangle
}

func (r maskRegion) Bounds() image.Rectangle { return r.rect }

type activeLayer struct {
	MaskedLayer
	support     image.Rectangle
	restoration *Restoration
	frame       *image.NRGBA64
	transform   func(int, int, rgb) rgb
}

func (f MaskedBlend) Apply(ctx context.Context, src image.Image) (Result, error) {
	b, err := bounds(ctx, src)
	if err != nil {
		return Result{}, err
	}
	c := f.config
	if c.Global == nil {
		return Result{}, fmt.Errorf("missing global filter")
	}
	d := Diagnostics{Filter: "MaskedBlend"}
	for i, l := range c.Layers {
		if l.Mask.Rect != b {
			return Result{}, fmt.Errorf("layer %d mask bounds differ from source", i)
		}
	}
	var layers []activeLayer
	for i, l := range c.Layers {
		support, count, runs, err := maskSupport(ctx, l.Mask)
		if err != nil {
			return Result{}, err
		}
		warn := func(msg string) { d.Warnings = append(d.Warnings, fmt.Sprintf("layer %d (%s): %s", i, l.Name, msg)) }
		if count == 0 {
			warn("insufficient mask support")
			continue
		}
		if runs > max(32, count/4) && runs > b.Dy() {
			warn("fragmented mask")
		}
		if l.Confidence < c.MinConfidence {
			warn("low confidence")
			continue
		}
		if l.Opacity == 0 {
			warn("zero opacity")
			continue
		}
		if c.Feather.ClosePixels > 0 {
			l.Mask, err = refineMask(ctx, src, l.Mask, FeatherConfig{ClosePixels: c.Feather.ClosePixels}, warn)
			if err != nil {
				return Result{}, err
			}
		}
		analysis := l.Mask
		if restore, ok := l.Filter.(Restoration); !ok || restore.config.Mode == Auto {
			analysis, err = analysisMask(ctx, l.Mask, c.Feather.ErodePixels)
			if err != nil {
				return Result{}, err
			}
		}
		if c.Feather.Method != FeatherNone {
			feather := c.Feather
			feather.ClosePixels = 0
			l.Mask, err = refineMask(ctx, src, l.Mask, feather, warn)
			if err != nil {
				return Result{}, err
			}
			support, _, _, err = maskSupport(ctx, l.Mask)
			if err != nil {
				return Result{}, err
			}
		}
		a := activeLayer{MaskedLayer: l, support: support}
		switch restore := l.Filter.(type) {
		case ResidualLAB, ChromaDenoise, CLAHE, Sharpen:
			// Neighborhood filters require context across band boundaries.
			a.frame, err = maskedRender(ctx, l.Filter, maskedSource{src, l.Mask})
			if err != nil {
				return Result{}, err
			}
		case Restoration:
			// Freeze one regional estimate before rendering any bands.
			if _, err := regionWithin(b, restore.config.AnalysisRegion); err != nil {
				return Result{}, err
			}
			if restore.config.Mode == Auto && restore.config.Strength > 0 {
				restore.config.ExcludeFrame = false
				report, err := restore.Estimate(ctx, maskedSource{src, analysis})
				if err != nil {
					return Result{}, err
				}
				restore.config.Mode = Manual
				restore.config.Manual = report.Parameters
			}
			restore.config.AnalysisRegion = image.Rectangle{}
			a.restoration = &restore
		default:
			probe := &pointSource{Image: maskedSource{src, analysis}}
			result, err := l.Filter.Apply(ctx, probe)
			if err != nil {
				return Result{}, err
			}
			if result.Diagnostics.Crop != nil || result.Diagnostics.AngleDegrees != nil || result.Image != nil {
				return Result{}, fmt.Errorf("expected a point transform")
			}
			for _, msg := range result.Diagnostics.Warnings {
				warn(msg)
			}
			a.transform = probe.transform
		}
		layers = append(layers, a)
	}
	dst, err := maskedRender(ctx, c.Global, src)
	if err != nil {
		return Result{}, err
	}
	if len(layers) == 0 {
		return finish(ctx, dst, d)
	}
	sums := make([][4]float32, b.Dx()*min(256, b.Dy()))
	overlap := false
	for y0 := b.Min.Y; y0 < b.Max.Y; y0 += 256 {
		band := b
		band.Min.Y = y0
		band.Max.Y = min(y0+256, b.Max.Y)
		clear(sums)
		for _, l := range layers {
			r := band.Intersect(l.support)
			if r.Empty() {
				continue
			}
			tile := l.frame
			if l.restoration != nil {
				var region image.Image = maskRegion{src, r}
				if s, ok := src.(interface {
					SubImage(image.Rectangle) image.Image
				}); ok {
					region = s.SubImage(r)
				}
				tile, err = maskedRender(ctx, *l.restoration, region)
				if err != nil {
					return Result{}, err
				}
			}
			for y := r.Min.Y; y < r.Max.Y; y++ {
				if err := ctx.Err(); err != nil {
					return Result{}, err
				}
				for x := r.Min.X; x < r.Max.X; x++ {
					w := float32(unit(float64(l.Mask.Gray16At(x, y).Y) * l.Opacity / 65535))
					if w == 0 {
						continue
					}
					var p linearPixel
					if tile != nil {
						p = linear(tile.NRGBA64At(x, y))
					} else {
						p = linear(straightAt(src, x, y))
						if l.transform != nil && p.alpha != 0 {
							q := l.transform(x, y, p.rgb)
							if q != p.rgb {
								p.rgb = q
								p = linear(p.encoded())
							}
						}
					}
					a := &sums[(y-y0)*b.Dx()+x-b.Min.X]
					for k, v := range p.rgb {
						a[k] += w * float32(v)
					}
					a[3] += w
				}
			}
		}
		for y := y0; y < band.Max.Y; y++ {
			if err := ctx.Err(); err != nil {
				return Result{}, err
			}
			for x := b.Min.X; x < b.Max.X; x++ {
				a := sums[(y-y0)*b.Dx()+x-b.Min.X]
				w := float64(a[3])
				if w == 0 {
					continue
				}
				overlap = overlap || w > 1
				old := dst.NRGBA64At(x, y)
				p := linear(old)
				for k, v := range p.rgb {
					p.rgb[k] = (float64(a[k]) + max(0, 1-w)*v) / max(1, w)
				}
				if c.Protection == ProtectGamut && (p.high() > 1 || p.low() < 0) {
					p.rgb = p.adjustChroma(unit(p.luminance()), 1, ProtectGamut)
				}
				out := p.encoded()
				out.A = old.A
				d.Applied = d.Applied || out != old
				dst.SetNRGBA64(x, y, out)
			}
		}
	}
	if overlap {
		d.Warnings = append(d.Warnings, "overlapping weights normalized")
	}
	return finish(ctx, dst, d)
}

// maskedSource excludes pixels from estimation without altering source colors.
type maskedSource struct {
	image.Image
	mask *image.Gray16
}

func (s maskedSource) At(x, y int) color.Color { return s.NRGBA64At(x, y) }
func (s maskedSource) NRGBA64At(x, y int) color.NRGBA64 {
	c := straightAt(s.Image, x, y)
	c.A = uint16((uint32(c.A)*uint32(s.mask.Gray16At(x, y).Y) + 32767) / 65535)
	return c
}

// ApplyMasked blends a filter into the original image with one coverage mask.
// A nil mask calls filter.Apply directly, including for geometry operations.
// Spatial corrections run with their original image coordinates and context.
func ApplyMasked(ctx context.Context, src image.Image, filter Filter, mask *image.Gray16) (Result, error) {
	if mask == nil {
		if v := reflect.ValueOf(filter); filter == nil || v.Kind() == reflect.Pointer && v.IsNil() {
			return Result{}, fmt.Errorf("nil filter")
		}
		return filter.Apply(ctx, src)
	}
	if !validMask(mask) {
		return Result{}, fmt.Errorf("invalid mask")
	}
	filter, err := maskFilter(filter, true)
	if err != nil {
		return Result{}, err
	}
	global := Exposure{}
	layer := MaskedLayer{Filter: filter, Mask: mask, Confidence: 1, Opacity: 1}
	return (MaskedBlend{MaskedBlendConfig{Global: global, Layers: []MaskedLayer{layer}}}).Apply(ctx, src)
}

func maskSupport(ctx context.Context, m *image.Gray16) (image.Rectangle, int, int, error) {
	var r image.Rectangle
	count, runs := 0, 0
	for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return r, 0, 0, err
		}
		on := false
		for x := m.Rect.Min.X; x < m.Rect.Max.X; x++ {
			if m.Gray16At(x, y).Y == 0 {
				on = false
				continue
			}
			if !on {
				runs++
				on = true
			}
			count++
			r = r.Union(image.Rect(x, y, x+1, y+1))
		}
	}
	return r, count, runs, nil
}
