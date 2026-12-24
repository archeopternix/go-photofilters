package filters

import (
	"context"
	"image"
	"math"
	"slices"
)

type restorationLimits struct{ gain, ev, blend, gamma, vibrance, floor float64 }

func (c RestorationConfig) limits() restorationLimits {
	l := [...]restorationLimits{
		RestorationNatural:      {2, 2, .8, 1.35, .15, .65},
		RestorationConservative: {1.4, 1, .5, 1.2, .08, .75},
		RestorationStrong:       {3, 3, 1, 1.6, .25, .65},
	}[c.Preset]
	l.gain = min(l.gain, c.MaxColorGain)
	l.ev = min(l.ev, c.MaxExposureEV)
	l.floor = max(l.floor, c.MinConfidence)
	return l
}

type restorationEvidence struct {
	pixels                    []linearPixel
	neutral, cast, gray       rgb
	castOK                    bool
	tone                      ToneEstimate
	colorSupport, toneSupport float64
	channels                  [3][7]float64
}

func restorationStats(ctx context.Context, src *image.NRGBA64, a Analysis) (restorationEvidence, error) {
	var e restorationEvidence
	neutral, ok, err := EstimateNeutral(ctx, src, NeutralForBalance)
	if err != nil {
		return e, err
	}
	e.neutral = neutral
	e.cast, e.castOK, err = EstimateNeutral(ctx, src, NeutralForCast)
	if err != nil {
		return e, err
	}
	e.tone, err = EstimateTone(ctx, src)
	if err != nil {
		return e, err
	}
	if a.ValidSamples == 0 {
		return e, nil
	}
	var channels [3][]float64
	var mean, square rgb
	var n float64
	b := src.Bounds()
	for y := 0; y < b.Dy(); y++ {
		if err := ctx.Err(); err != nil {
			return e, err
		}
		for x := 0; x < b.Dx(); x++ {
			p := linear(src.NRGBA64At(x, y))
			e.pixels = append(e.pixels, p)
			if p.alpha == 0 {
				continue
			}
			l := p.luminance()
			for i, v := range p.rgb {
				channels[i] = append(channels[i], v)
			}
			if l < a.P05 || l > a.P95 || p.low() < .003 || p.high() > .98 {
				continue
			}
			n++
			for i, v := range p.rgb {
				e.gray[i] += v
				mean[i] += v / l
				square[i] += v * v / (l * l)
			}
		}
	}
	var diversity, disagreement float64
	for i, ch := range channels {
		slices.Sort(ch)
		for j, q := range [...]float64{.005, .01, .05, .5, .95, .99, .995} {
			e.channels[i][j] = quantile(q, ch)
		}
		if n > 0 {
			e.gray[i] /= n
			diversity += max(0, square[i]/n-math.Pow(mean[i]/n, 2))
		}
	}
	// Independent evidence for tone allows dark images to improve even without reliable color.
	support := unit(float64(a.ValidSamples) / 256)
	span := unit((a.P99 - a.P01) / .08)
	if e.tone.Applicable || a.Median < .06 && a.P99 > .035 {
		e.toneSupport = support * (.45 + .35*span + .2*unit(a.P95/.1))
	}
	if !ok || n < 32 || diversity < .002 || e.neutral.low() <= 0 {
		return e, nil
	}
	for i, v := range e.gray {
		disagreement = max(disagreement, math.Abs(v/e.gray.luminance()-neutral[i]/e.neutral.luminance()))
	}
	e.colorSupport = support * unit(n/(.25*float64(a.ValidSamples))) * unit(diversity/.015) * unit(1-disagreement) * unit(e.gray.low()/.04)
	return e, ctx.Err()
}

// Limit the slope of the blended stretch, including the independent clip policy.
func stretchBlend(black, white, cap, blend float64, clip bool) float64 {
	if white-black < .04 {
		return 0
	}
	slope := (max(white, .985) - min(black, .015)) / (white - black)
	if clip {
		slope = 1 / (white - black)
	}
	if slope > 1 {
		return min(blend, (cap-1)/(slope-1))
	}
	return blend
}

type proposal func(*RestorationParameters)

func (e restorationEvidence) proposals(c RestorationConfig, r *RestorationReport) [][]proposal {
	l := c.limits()
	a := r.Before
	var balance, fade, cast, tone, shadows, highlights, vibrance []proposal
	bounded := false
	if e.colorSupport >= l.floor {
		for _, sample := range []rgb{e.neutral, e.gray} {
			var gains rgb
			for i, v := range sample {
				gains[i] = clamp(sample.luminance()/v, 1/l.gain, l.gain)
			}
			balance = append(balance, func(p *RestorationParameters) { p.WhiteBalance.Gains = gains; p.WhiteBalance.Blend = l.blend })
		}
		if e.neutral[0] > e.neutral[1] && e.neutral[1] > e.neutral[2] && e.castOK {
			k, t := EstimateWhiteBalance(e.neutral)
			g, _ := WhiteBalanceGains(int(math.Round(k)), int(math.Round(t)))
			for i := range g {
				g[i] = clamp(g[i], 1/l.gain, l.gain)
			}
			balance = append(balance, func(p *RestorationParameters) { p.WhiteBalance.Gains = g; p.WhiteBalance.Blend = l.blend })
		}
		f := r.Parameters.FilmFade
		f.Blend = l.blend
		var spans rgb
		safeCast := e.castOK
		offsets := EstimateColorCast(e.cast)
		for i, q := range e.channels {
			f.Black[i], f.White[i] = q[1], q[5]
			spans[i] = q[5] - q[1]
			f.Blend = stretchBlend(q[1], q[5], l.gain, f.Blend, c.Protection == ClipGamut)
			offsets[i] = clamp(offsets[i], -.025, .025)
			safeCast = safeCast && q[0]+offsets[i] >= 0 && q[6]+offsets[i] <= 1
		}
		if spans.low() >= .04 && spans.high() <= 1.6*spans.low() && f.Blend > 0 {
			bounded = f.Blend < l.blend
			fade = append(fade, func(p *RestorationParameters) { p.FilmFade = f })
		}
		if safeCast {
			cast = append(cast, func(p *RestorationParameters) { p.ColorCast.Offsets = offsets; p.ColorCast.Blend = l.blend })
		}
		vibrance = append(vibrance, func(p *RestorationParameters) { p.Vibrance.Amount = l.vibrance })
	} else {
		r.Warnings = append(r.Warnings, "Low color confidence")
	}
	if e.toneSupport >= l.floor {
		blend := stretchBlend(a.P01, a.P99, l.gain, .7, false)
		if blend > 0 {
			bounded = bounded || blend < .7
			tone = append(tone, func(p *RestorationParameters) { p.Levels.Black = a.P01; p.Levels.White = a.P99; p.Levels.Blend = blend })
		}
		if a.Median > 0 && a.Median < .12 && (!e.tone.Applicable || e.tone.Exposure > 0 || a.Median < .04) {
			ev := clamp(math.Log2(.16/a.Median), 0, l.ev)
			for _, v := range []float64{ev / 2, ev} {
				tone = append(tone, func(p *RestorationParameters) { p.Exposure.EV = v })
			}
		}
		if a.P95 > .65 && a.Median < .12 {
			tone = append(tone, func(p *RestorationParameters) { p.Gamma.Gamma = l.gamma })
		}
		if e.tone.Shadows > 0 {
			shadows = append(shadows, func(p *RestorationParameters) { p.Shadows.Amount = min(.15, e.tone.Shadows) })
		}
		if e.tone.Highlights > 0 {
			highlights = append(highlights, func(p *RestorationParameters) { p.Highlights.Amount = min(.15, e.tone.Highlights) })
		}
	} else {
		r.Warnings = append(r.Warnings, "Insufficient tonal signal")
	}
	if bounded {
		r.Warnings = append(r.Warnings, "Stretch slope bounded")
	}
	return [][]proposal{balance, fade, cast, tone, shadows, highlights, vibrance}
}
