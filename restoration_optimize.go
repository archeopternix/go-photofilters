package filters

import (
	"context"
	"image"
	"math"
)

// Compare the same spatial samples in every candidate. Measure chroma
// variation only on smooth source areas, and ordering on supported edges.
func (e restorationEvidence) score(ctx context.Context, img *image.NRGBA64) (float64, bool, error) {
	w := img.Bounds().Dx()
	row := make([]linearPixel, w)
	var left linearPixel
	var beforeEdge, afterEdge, beforeNoise, afterNoise float64
	var count, clipped, neutralCount int
	var bias, chroma, dark, bright, sum, squares float64
	var hist [256]int
	for i, a := range e.pixels {
		if i%1024 == 0 && ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		x := i % w
		b := linear(img.NRGBA64At(x, i/w))
		up, prev := row[x], left
		row[x], left = b, b
		if a.alpha == 0 {
			continue
		}
		count++
		if (a.low() > 0 && b.low() == 0) || (a.high() < 1 && b.high() >= 1) {
			clipped++
		}
		y := b.luminance()
		hist[min(255, int(256*y))]++
		sum += y
		squares += y * y
		dark += max(0, .03-y)
		bright += max(0, y-.92)
		if a.luminance() > .04 && a.luminance() < .8 {
			sat := (b.high() - b.low()) / max(.01, b.high())
			chroma += min(.3, sat)
			if a.high()-a.low() < .3*a.high() {
				bias += sat
				neutralCount++
			}
		}
		for dir, neighbor := range [2]linearPixel{prev, up} {
			if dir == 0 && x == 0 || dir == 1 && i < w || neighbor.alpha == 0 {
				continue
			}
			other := e.pixels[i-[2]int{1, w}[dir]]
			dy, dz := a.luminance()-other.luminance(), y-neighbor.luminance()
			if math.Abs(dy) > .025 {
				if dy*dz < 0 {
					return 0, false, nil
				}
				beforeEdge += math.Abs(dy)
				afterEdge += math.Abs(dz)
			} else if math.Abs(dy) < .01 {
				for k := range a.rgb {
					beforeNoise += math.Abs(a.rgb[k] - other.rgb[k] - dy)
					afterNoise += math.Abs(b.rgb[k] - neighbor.rgb[k] - dz)
				}
			}
		}
	}
	if count == 0 || clipped*200 > count || afterEdge < .85*beforeEdge || afterNoise > 2*beforeNoise+1e-8 {
		return 0, false, nil
	}
	n := float64(count)
	var median float64
	for j, v := range hist {
		count -= v
		if count <= int(n)/2 {
			median = (float64(j) + .5) / 256
			break
		}
	}
	contrast := math.Sqrt(max(0, squares/n-math.Pow(sum/n, 2)))
	// Reward usable contrast, neutral midtones and modest chroma. Do not
	// chase a single middle gray or reward expansion beyond normal contrast.
	score := 2*min(.24, contrast) - math.Abs(math.Log2(median/clamp(median, .12, .22)))*.25
	score += chroma/n - bias/float64(max(1, neutralCount)) - (4*dark+3*bright+10*float64(clipped))/n
	return score, true, ctx.Err()
}

// A coordinate has at most one active stage. Identity wins ties first,
// then prefer the smaller pixel change and finally retain proposal order.
func smallerChange(src, a, b *image.NRGBA64) bool {
	var da, db float64
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			u, v, w := linear(src.NRGBA64At(x, y)), linear(a.NRGBA64At(x, y)), linear(b.NRGBA64At(x, y))
			for i, t := range u.rgb {
				da += math.Abs(t - v.rgb[i])
				db += math.Abs(t - w.rgb[i])
			}
		}
	}
	return da < db
}

func (f Restoration) optimize(ctx context.Context, src *image.NRGBA64, r *RestorationReport) error {
	e, err := restorationStats(ctx, src, r.Before)
	if err != nil {
		return err
	}
	if r.Before.Clipping.Black+r.Before.Clipping.White > 0 {
		r.Warnings = append(r.Warnings, "Clipped channels detected", "Lost detail cannot be recovered")
	}
	groups := e.proposals(f.config, r)
	initial, _, err := e.score(ctx, src)
	if err != nil {
		return err
	}
	best, output := initial, src
	identity := r.Parameters
	renders := 1
	rejected := false
	for pass := 0; pass < 2; pass++ {
		start := best
		for group, choices := range groups {
			if len(choices) == 0 {
				continue
			}
			base := r.Parameters
			// Each coordinate includes identity. Levels, EV and gamma compete
			// within one coordinate so only one primary tone correction survives.
			switch group {
			case 0:
				base.WhiteBalance = identity.WhiteBalance
			case 1:
				base.FilmFade = identity.FilmFade
			case 2:
				base.ColorCast = identity.ColorCast
			case 3:
				base.Levels, base.Exposure, base.Gamma = identity.Levels, identity.Exposure, identity.Gamma
			case 4:
				base.Shadows = identity.Shadows
			case 5:
				base.Highlights = identity.Highlights
			case 6:
				base.Vibrance = identity.Vibrance
			}
			for j := -1; j < len(choices) && renders < 48; j++ {
				p := base
				if j >= 0 {
					choices[j](&p)
				}
				if p == r.Parameters {
					continue
				}
				out, err := f.render(ctx, src, p)
				if err != nil {
					return err
				}
				renders++
				score, safe, err := e.score(ctx, out.Image)
				if err != nil {
					return err
				}
				if !safe {
					rejected = true
					continue
				}
				if score > best || score == best && (j < 0 || r.Parameters != base && smallerChange(src, out.Image, output)) {
					best, r.Parameters, output = score, p, out.Image
				}
			}
		}
		if best-start < .005 {
			break
		}
	}
	if rejected {
		r.Warnings = append(r.Warnings, "Unsafe restoration candidates rejected")
	}
	if best-initial < .03 {
		r.Parameters = identity
		r.Warnings = append(r.Warnings, "No reliable improvement")
		return ctx.Err()
	}
	r.After, err = Analyze(ctx, output, AnalysisOptions{MaxEdge: f.config.MaxSampleEdge})
	if err != nil {
		return err
	}
	r.After.Region = r.Region
	p := r.Parameters
	r.Confidence = 1
	bonus := min(.1, (best-initial)*.25)
	if p.WhiteBalance != identity.WhiteBalance || p.FilmFade != identity.FilmFade || p.ColorCast != identity.ColorCast || p.Vibrance != identity.Vibrance {
		r.ColorConfidence = unit(e.colorSupport + bonus)
		r.Confidence = min(r.Confidence, r.ColorConfidence)
	}
	if p.Levels != identity.Levels || p.Exposure != identity.Exposure || p.Gamma != identity.Gamma || p.Shadows != identity.Shadows || p.Highlights != identity.Highlights {
		r.ToneConfidence = unit(e.toneSupport + bonus)
		r.Confidence = min(r.Confidence, r.ToneConfidence)
	}
	return ctx.Err()
}
