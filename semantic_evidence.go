package filters

import (
	"context"
	"image"
	"image/color"
	"math"
	"strings"
)

type regionEvidence struct {
	mask        *image.Gray16
	gain        rgb // natural log of channel gains
	ev          float64
	color, tone bool
}

// Discard isolated specks only for masks already identified as fragmented.
func cleanFragments(ctx context.Context, m *image.Gray16) (*image.Gray16, error) {
	out := copyMask(m)
	for y := m.Rect.Min.Y; y < m.Rect.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := m.Rect.Min.X; x < m.Rect.Max.X; x++ {
			if m.Gray16At(x, y).Y == 0 {
				continue
			}
			neighbors := 0
			for j := -1; j <= 1; j++ {
				for i := -1; i <= 1; i++ {
					if m.Gray16At(x+i, y+j).Y != 0 {
						neighbors++
					}
				}
			}
			if neighbors < 3 {
				out.SetGray16(x, y, color.Gray16{})
			}
		}
	}
	return out, nil
}

func measureRegion(ctx context.Context, src image.Image, r SemanticRegion, c SemanticRestorationConfig, s *SemanticRegionReport, threshold float64, warn func(string)) (regionEvidence, error) {
	e := regionEvidence{mask: r.Mask}
	b, count, runs, err := maskSupport(ctx, r.Mask)
	if err != nil {
		return e, err
	}
	minCount := (r.Mask.Rect.Dx()*r.Mask.Rect.Dy() + 999) / 1000
	s.Support = count
	if count < minCount {
		s.Rejection = "insufficient mask support"
		return e, nil
	}
	if runs > max(32, count/4) && runs > r.Mask.Rect.Dy() {
		s.Confidence *= .8
		warn("fragmented mask, reduced confidence")
		e.mask, err = cleanFragments(ctx, r.Mask)
		if err != nil {
			return e, err
		}
	}
	if s.Confidence < threshold {
		s.Rejection = "low confidence"
		return e, nil
	}
	m := e.mask
	if c.Feather.ClosePixels > 0 {
		m, err = refineMask(ctx, src, m, FeatherConfig{ClosePixels: c.Feather.ClosePixels}, warn)
		if err != nil {
			return e, err
		}
	}
	m, err = analysisMask(ctx, m, c.Feather.ErodePixels)
	if err != nil {
		return e, err
	}
	s.Support = 0
	var mass, noise, pairs float64
	var clipped rgb
	for y := b.Min.Y; y < b.Max.Y; y++ {
		if err := ctx.Err(); err != nil {
			return e, err
		}
		var last float64
		adjacent := false
		for x := b.Min.X; x < b.Max.X; x++ {
			w := float64(m.Gray16At(x, y).Y) / 65535
			if w == 0 {
				adjacent = false
				continue
			}
			p := linear(straightAt(src, x, y))
			w *= p.alpha
			if w == 0 {
				adjacent = false
				continue
			}
			s.Support++
			mass += w
			for k, v := range p.rgb {
				s.MeanRGB[k] += v * w
				if v <= .001 || v >= .999 {
					clipped[k] += w
				}
			}
			l := p.luminance()
			if adjacent && math.Abs(last-l) < .05 {
				noise += math.Abs(last - l)
				pairs++
			}
			last, adjacent = l, true
		}
	}
	if s.Support < minCount || mass == 0 {
		s.Rejection = "insufficient usable pixels after erosion"
		return e, nil
	}
	s.Noise = noise / max(1, pairs)
	for k := range s.MeanRGB {
		s.MeanRGB[k] /= mass
		s.Clipped[k] = clipped[k] >= mass*.05
	}
	mean := rgb(s.MeanRGB)
	s.Luminance = mean.luminance()
	s.MeanLAB[0], s.MeanLAB[1], s.MeanLAB[2] = lab(pixel{r: mean[0], g: mean[1], b: mean[2]})
	if s.Luminance < .002 || s.Luminance > .998 {
		s.Rejection = "region lacks usable tonal detail"
		return e, nil
	}
	// Only explicit color evidence or plausible neutrals inform white balance.
	target := rgb{s.Luminance, s.Luminance, s.Luminance}
	e.color = mean.high()-mean.low() < .18*s.Luminance && !strings.Contains(strings.ToLower(r.ClassName), "skin")
	if expected := r.ExpectedColor; expected != nil {
		observed := s.MeanRGB
		target = expected.Mean
		if expected.Space == "lab" {
			observed = s.MeanLAB
			target = labRGB(expected.Mean[0], expected.Mean[1], expected.Mean[2])
		}
		for k, spread := range expected.Spread {
			if spread > 0 {
				z := math.Abs(observed[k]-expected.Mean[k]) / spread
				s.Reliability = min(s.Reliability, 2/max(2, z))
			}
		}
		e.color = target.low() > 1e-6
		e.tone = target.luminance() > .002
		if e.tone {
			e.ev = math.Log2(target.luminance() / s.Luminance)
		}
	} else if s.Luminance < .08 && !c.Region.Scene.LowKey {
		e.tone = true
		e.ev = math.Log2(.08 / s.Luminance)
	}
	if e.color {
		for k, v := range mean {
			if !s.Clipped[k] {
				e.gain[k] = math.Log(target[k] / target.luminance() * s.Luminance / max(.001, v))
			}
		}
	}
	ref := max(1, float64(r.Mask.Rect.Dx()*r.Mask.Rect.Dy())*.01)
	s.Weight = s.Confidence * min(1, math.Sqrt(mass/ref)) * s.Reliability
	return e, nil
}
