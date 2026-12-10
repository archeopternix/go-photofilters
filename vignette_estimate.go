package filters

import (
	"context"
	"fmt"
	"image"
	"math"

	"gonum.org/v1/gonum/optimize"
)

// VignetteEstimateOptions controls the gain limit, sample edge, and source-coordinate region.
type VignetteEstimateOptions struct {
	MaxGain        float64
	SampleSize     int
	AnalysisRegion image.Rectangle
}

// VignetteEstimate reports a profile, heuristic confidence, and image acceptance counts.
type VignetteEstimate struct {
	Profile            VignetteProfile
	Confidence         float64
	Warnings           []string
	Accepted, Rejected int
}

// DefaultVignetteEstimateOptions samples up to 512 pixels per edge and caps gains at 3.
func DefaultVignetteEstimateOptions() VignetteEstimateOptions {
	return VignetteEstimateOptions{MaxGain: 3, SampleSize: defaultSampleEdge}
}

func validateVignetteOptions(o VignetteEstimateOptions) error {
	if !finite(o.MaxGain) || o.MaxGain < 1 {
		return fmt.Errorf("maximum vignette gain must be finite and at least one")
	}
	return sampleEdge(o.SampleSize)
}

// EstimateVignette estimates a conservative optical profile from a single image.
func EstimateVignette(ctx context.Context, src image.Image, values ...VignetteEstimateOptions) (VignetteEstimate, error) {
	o, err := configValue("EstimateVignette", DefaultVignetteEstimateOptions(), values)
	if err != nil {
		return VignetteEstimate{}, err
	}
	if err := validateVignetteOptions(o); err != nil {
		return VignetteEstimate{}, err
	}
	s, err := sampleImage(ctx, src, o.AnalysisRegion, o.SampleSize)
	if err != nil {
		return VignetteEstimate{}, err
	}
	bins, err := vignetteBins(ctx, s)
	if err != nil {
		return VignetteEstimate{}, err
	}
	e, err := fitVignette(ctx, bins, s.source.Size(), o.MaxGain)
	if err != nil {
		return VignetteEstimate{}, err
	}
	if e.Profile.Strength > 0 {
		e.Accepted = 1
	} else {
		e.Rejected = 1
	}
	return e, nil
}

const gradientSide = 16
const gradientCellCount = gradientSide * gradientSide

type gradientBin struct {
	u, v, gx, gy float64
	count        int
}

func vignetteBins(ctx context.Context, s sampledImage) ([gradientCellCount]gradientBin, error) {
	var out [gradientCellCount]gradientBin
	if s.width < 7 || s.height < 7 {
		return out, ctx.Err()
	}
	type gradientSamples struct {
		u, v   float64
		gx, gy []float64
	}
	var samples [gradientCellCount]gradientSamples
	regionX, regionY := float64(s.region.Min.X-s.source.Min.X), float64(s.region.Min.Y-s.source.Min.Y)
	w, h := float64(s.source.Dx()), float64(s.source.Dy())
	sx, sy := float64(s.region.Dx())/float64(s.width), float64(s.region.Dy())/float64(s.height)
	scale := max(w, h)
	spanX, spanY := 2*sx/scale, 2*sy/scale
	valid := func(p linearPixel) bool { return p.alpha >= .85 && p.low() > .009 && p.high() < .97 }
	for y := 1; y < s.height-1; y++ {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		v := (regionY + (float64(y)+.5)*sy) / h
		for x := 1; x < s.width-1; x++ {
			i := y*s.width + x
			center, left, right, top, bottom := s.pixels[i], s.pixels[i-1], s.pixels[i+1], s.pixels[i-s.width], s.pixels[i+s.width]
			if !valid(center) || !valid(left) || !valid(right) || !valid(top) || !valid(bottom) {
				continue
			}
			a, b, c, d := left.luminance(), right.luminance(), top.luminance(), bottom.luminance()
			l := center.luminance()
			if max(math.Abs(a-l), math.Abs(b-l), math.Abs(c-l), math.Abs(d-l)) > .11*l || center.high()-center.low() > .8*l {
				continue
			}
			gx, gy := math.Log(b/a)/spanX, math.Log(d/c)/spanY
			if math.Hypot(gx, gy) > 5 {
				continue
			}
			u := (regionX + (float64(x)+.5)*sx) / w
			bin := &samples[min(gradientSide-1, int(v*gradientSide))*gradientSide+min(gradientSide-1, int(u*gradientSide))]
			bin.u, bin.v = bin.u+u, bin.v+v
			bin.gx, bin.gy = append(bin.gx, gx), append(bin.gy, gy)
		}
	}
	for i, s := range samples {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if n := len(s.gx); n >= 2 {
			out[i] = gradientBin{u: s.u / float64(n), v: s.v / float64(n), gx: median(s.gx), gy: median(s.gy), count: n}
		}
	}
	return out, ctx.Err()
}

type fitPoint struct {
	gradientBin
	group, quadrant int
	weight          float64
}

func makeFitPoints(bins [gradientCellCount]gradientBin, size image.Point) ([]fitPoint, int) {
	points := make([]fitPoint, 0, gradientCellCount)
	var groupCounts [32]int
	var quadrantCounts [4]int
	var rings [4]int
	for _, b := range bins {
		if b.count == 0 {
			continue
		}
		x, y := (b.u-.5)*float64(size.X), (b.v-.5)*float64(size.Y)
		r := math.Hypot(x, y) / (.5 * math.Hypot(float64(size.X), float64(size.Y)))
		ring := min(3, int(4*r))
		a := (math.Atan2(y, x) + math.Pi) / (2 * math.Pi)
		group := ring*8 + min(7, int(8*a))
		quadrant := min(3, int(4*a))
		groupCounts[group]++
		quadrantCounts[quadrant]++
		rings[ring]++
		points = append(points, fitPoint{gradientBin: b, group: group, quadrant: quadrant})
	}
	if len(points) < 24 || rings[0] < 2 || rings[1]+rings[2] < 12 || rings[2]+rings[3] < 8 {
		return nil, 0
	}
	for _, n := range quadrantCounts {
		if n < 4 {
			return nil, 0
		}
	}
	groups := 0
	for _, n := range groupCounts {
		if n > 0 {
			groups++
		}
	}
	for i := range points {
		points[i].weight = 1 / float64(groupCounts[points[i].group])
	}
	return points, groups
}

func modelGradient(m radialModel, u, v float64) (float64, float64) {
	// Differentiate in physical image coordinates. Finite differences handle the gain cap.
	const step = .004
	dx, dy := step/m.width, step/m.height
	gx := math.Log(m.gain(u-dx, v)/m.gain(u+dx, v)) / (2 * step)
	gy := math.Log(m.gain(u, v-dy)/m.gain(u, v+dy)) / (2 * step)
	return gx, gy
}

func fitVignette(ctx context.Context, bins [gradientCellCount]gradientBin, size image.Point, maxGain float64) (VignetteEstimate, error) {
	e := VignetteEstimate{Profile: DefaultVignetteProfile()}
	e.Profile.MaxGain = maxGain
	points, groups := makeFitPoints(bins, size)
	if len(points) == 0 || maxGain == 1 {
		e.Warnings = []string{"insufficient spatial coverage or gain range for vignette estimation"}
		return e, ctx.Err()
	}
	losses := func(p VignetteProfile) (float64, [4]float64) {
		m := newRadialModel(p, size.X, size.Y)
		var total float64
		var quadrant [4]float64
		for _, q := range points {
			gx, gy := modelGradient(m, q.u, q.v)
			r := math.Hypot(q.gx-gx, q.gy-gy)
			const scale = .12
			loss := .5 * r * r
			if r > scale {
				loss = scale * (r - .5*scale)
			}
			total += q.weight * loss
			quadrant[q.quadrant] += q.weight * loss
		}
		return total, quadrant
	}
	base, baseParts := losses(e.Profile)
	if base < 1e-5 {
		e.Warnings = []string{"image gradients provide little evidence of optical falloff"}
		return e, ctx.Err()
	}
	best := e.Profile
	score := base
	limit := min(4, maxGain-1)
	for _, strength := range []float64{.12, .3, .6, 1, 1.6, 2.4} {
		for _, exponent := range []float64{1.5, 2, 3, 4} {
			if err := ctx.Err(); err != nil {
				return VignetteEstimate{}, err
			}
			p := e.Profile
			p.Strength, p.Exponent = min(strength, limit), exponent
			if f, _ := losses(p); f < score {
				best, score = p, f
			}
		}
	}
	circular := func(x []float64) (VignetteProfile, bool) {
		p := e.Profile
		p.Strength, p.Exponent = x[0], x[1]
		return p, inRange(p.Strength, 0, limit) && inRange(p.Exponent, 1.1, 5)
	}
	if p, f, ok := refineVignette(ctx, losses, circular, []float64{best.Strength, best.Exponent}, 120); ok && f < score {
		best, score = p, f
	}
	if err := ctx.Err(); err != nil {
		return VignetteEstimate{}, err
	}
	if groups >= 18 && score < base*.9 {
		elliptical := func(x []float64) (VignetteProfile, bool) {
			p, ok := circular(x)
			p.CenterX, p.CenterY, p.Aspect, p.Rotation = x[2], x[3], math.Exp(x[4]), x[5]
			return p, ok && inRange(x[2], .30, .70) && inRange(x[3], .30, .70) && inRange(x[4], -.7, .7) && inRange(x[5], -180, 180)
		}
		start := []float64{best.Strength, best.Exponent, .5, .5, .08, 0}
		startScore := score
		for _, center := range [][2]float64{{.5, .5}, {.43, .5}, {.57, .5}, {.5, .43}, {.5, .57}} {
			for _, shape := range [][2]float64{{0, 0}, {.35, 0}, {-.35, 0}, {.35, 45}, {-.35, 45}} {
				if err := ctx.Err(); err != nil {
					return VignetteEstimate{}, err
				}
				x := []float64{best.Strength, best.Exponent, center[0], center[1], shape[0], shape[1]}
				p, _ := elliptical(x)
				if f, _ := losses(p); f < startScore {
					start, startScore = x, f
				}
			}
		}
		if p, f, ok := refineVignette(ctx, losses, elliptical, start, 260); ok && f < score*.88 && score-f > .035*base {
			best, score = p, f
		}
	}
	if err := ctx.Err(); err != nil {
		return VignetteEstimate{}, err
	}
	_, newParts := losses(best)
	improve := unit(1 - score/base)
	agreement := 0
	for i, v := range baseParts {
		if v > 0 && newParts[i] < .91*v {
			agreement++
		}
	}
	confidence := unit(.25 + .55*improve + .13*float64(agreement)/4 + .10*min(1, float64(groups)/25))
	e.Confidence = confidence
	if best.Strength < .035 || improve < .20 || agreement < 3 || confidence < .60 {
		e.Warnings = []string{"radial falloff is ambiguous across image regions"}
		return e, nil
	}
	if err := validateProfile(best); err != nil {
		e.Warnings = []string{"vignette fitting produced an invalid profile"}
		return e, nil
	}
	e.Profile = best
	return e, nil
}

func refineVignette(ctx context.Context, losses func(VignetteProfile) (float64, [4]float64), decode func([]float64) (VignetteProfile, bool), start []float64, budget int) (VignetteProfile, float64, bool) {
	if ctx.Err() != nil {
		return VignetteProfile{}, 0, false
	}
	problem := optimize.Problem{
		Func: func(x []float64) float64 {
			p, ok := decode(x)
			if !ok || ctx.Err() != nil {
				return 1e6
			}
			score, _ := losses(p)
			if !finite(score) {
				return 1e6
			}
			return score
		},
		Status: func() (optimize.Status, error) {
			if err := ctx.Err(); err != nil {
				return optimize.Failure, err
			}
			return optimize.NotTerminated, nil
		},
	}
	settings := &optimize.Settings{
		FuncEvaluations: budget, MajorIterations: budget,
		Converger: &optimize.FunctionConverge{Absolute: 1e-8, Iterations: 15},
	}
	result, err := optimize.Minimize(problem, start, settings, &optimize.NelderMead{SimplexSize: .035})
	if err != nil || result == nil || !finite(result.F) {
		return VignetteProfile{}, 0, false
	}
	if result.Status.Early() && result.Status != optimize.FunctionEvaluationLimit && result.Status != optimize.IterationLimit {
		return VignetteProfile{}, 0, false
	}
	p, ok := decode(result.X)
	return p, result.F, ok
}
