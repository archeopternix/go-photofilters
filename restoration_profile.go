package filters

import (
	"fmt"
	"math"
)

// RestorationValues holds resolved global and local corrections in processing units.
// It contains no references and can be copied to retain an immutable estimate.
type RestorationValues struct {
	RestorationParameters
	Residual               ResidualLAB
	Denoise                ChromaDenoise
	LocalContrast, Clarity float64
}

// RestorationField describes one continuous parameter in a set of corrections.
type RestorationField struct {
	Key               string
	Value             *float64
	Min, Neutral, Max float64
}

// Fields returns editable references into v. Gains and gamma are relative to one.
func (v *RestorationValues) Fields() []RestorationField {
	fields := []RestorationField{
		{"exposure", &v.Exposure.EV, -5, 0, 5},
		{"gamma", &v.Gamma.Gamma, .2, 1, 5},
		{"shadows", &v.Shadows.Amount, 0, 0, 1},
		{"highlights", &v.Highlights.Amount, 0, 0, 1},
		{"vibrance", &v.Vibrance.Amount, -1, 0, 1},
		{"clarity", &v.Clarity, -1, 0, 1},
		{"local_contrast", &v.LocalContrast, 0, 0, 1},
		{"chroma_denoise", &v.Denoise.Amount, 0, 0, 1},
		{"white_balance.blend", &v.WhiteBalance.Blend, 0, 0, 1},
		{"film_fade.blend", &v.FilmFade.Blend, 0, 0, 1},
		{"color_cast.blend", &v.ColorCast.Blend, 0, 0, 1},
		{"levels.blend", &v.Levels.Blend, 0, 0, 1},
		{"levels.black", &v.Levels.Black, 0, 0, 1},
		{"levels.white", &v.Levels.White, 0, 1, 1},
		{"residual.blend", &v.Residual.Amount, 0, 0, 1},
	}
	for i, ch := range []string{"red", "green", "blue"} {
		fields = append(fields,
			RestorationField{"white_balance." + ch, &v.WhiteBalance.Gains[i], .25, 1, 4},
			RestorationField{"film_fade.black_" + ch, &v.FilmFade.Black[i], 0, 0, 1},
			RestorationField{"film_fade.white_" + ch, &v.FilmFade.White[i], 0, 1, 1},
			RestorationField{"color_cast.gain_" + ch, &v.ColorCast.Gains[i], .25, 1, 4},
			RestorationField{"color_cast.offset_" + ch, &v.ColorCast.Offsets[i], -.25, 0, .25})
	}
	for i, band := range []string{"shadows", "midtones", "highlights"} {
		fields = append(fields,
			RestorationField{"residual." + band + "_a", &v.Residual.Offsets[i][0], -8, 0, 8},
			RestorationField{"residual." + band + "_b", &v.Residual.Offsets[i][1], -12, 0, 12})
	}
	return fields
}

// RelativeAdjustment scales the deviation from neutral. Offset is a fraction
// of the full parameter range, used when a ratio would be unstable.
type RelativeAdjustment struct {
	Scale  float64 `json:"scale"`
	Offset float64 `json:"offset,omitempty"`
}
type RestorationProfile map[string]RelativeAdjustment

// ProfileFrom compares resolved values to the original estimate, never to
// the last profile applied to it. Only changed fields are retained.
func (v RestorationValues) ProfileFrom(base RestorationValues) RestorationProfile {
	profile := RestorationProfile{}
	original := base.Fields()
	for i, f := range v.Fields() {
		before, after := *original[i].Value, *f.Value
		if before == after {
			continue
		}
		span := f.Max - f.Min
		var d RelativeAdjustment
		switch {
		case after == f.Neutral: // Scale zero disables this correction on any image.
		case math.Abs(before-f.Neutral) < span*.001:
			d = RelativeAdjustment{Scale: 1, Offset: (after - before) / span}
		default:
			d.Scale = (after - f.Neutral) / (before - f.Neutral)
		}
		profile[f.Key] = d
	}
	return profile
}

// Apply resolves a profile against a fresh estimate without modifying either.
func (p RestorationProfile) Apply(base RestorationValues) (RestorationValues, error) {
	seen := 0
	for _, f := range base.Fields() {
		d, ok := p[f.Key]
		if !ok {
			continue
		}
		if !finite(d.Scale) || !inRange(d.Offset, -1, 1) {
			return RestorationValues{}, fmt.Errorf("invalid adjustment for %s", f.Key)
		}
		x := f.Neutral + (*f.Value-f.Neutral)*d.Scale + (f.Max-f.Min)*d.Offset
		*f.Value = clamp(x, f.Min, f.Max)
		seen++
	}
	if seen != len(p) {
		return RestorationValues{}, fmt.Errorf("unknown restoration parameter")
	}
	// Keep the black and white points ordered even when a new photo has
	// substantially less dynamic range than the reference.
	constrain := func(black, white *float64) {
		if *white-*black < 1e-6 {
			mid := clamp((*black+*white)/2, .005, .995)
			*black, *white = mid-.005, mid+.005
		}
	}
	constrain(&base.Levels.Black, &base.Levels.White)
	for i := range base.FilmFade.Black {
		constrain(&base.FilmFade.Black[i], &base.FilmFade.White[i])
	}
	return base, nil
}
