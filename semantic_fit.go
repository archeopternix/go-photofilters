package filters

import (
	"fmt"
	"math"
	"strings"
)

func colorStrength(h SceneHints) float64 {
	strength := 1.
	if h.IntentionalWarmLight {
		strength *= .15
	}
	if h.Monochrome {
		strength *= .1
	}
	if h.LowKey {
		strength *= .7
	}
	return strength
}
func effectiveGain(p RestorationParameters, k int) float64 {
	return math.Log(1 + p.WhiteBalance.Blend*(p.WhiteBalance.Gains[k]-1))
}

// Robustly combine log gains with the classical estimate as a prior.
// A Huber influence limit prevents one unlikely color swatch dominating.
func (r *SemanticReport) combine(c SemanticRestorationConfig, regions []regionEvidence, prior float64) {
	p := &r.Global

	strength := colorStrength(c.Region.Scene)
	limit := math.Log(c.Global.limits().gain)
	var spread float64
	for k := range 3 {
		base := effectiveGain(*p, k)
		center := base
		for range 12 {
			sum, total := base*prior, prior
			for i, e := range regions {
				s := r.Regions[i]
				if !e.color || s.Clipped[k] {
					continue
				}
				w := s.Weight * min(1, .18/max(.0001, math.Abs(e.gain[k]-center)))
				sum += w * e.gain[k]
				total += w
			}
			next := sum / total
			if math.Abs(next-center) < 1e-6 {
				center = next
				break
			}
			center = next
		}
		var deviation, mass float64
		for i, e := range regions {
			s := r.Regions[i]
			if !e.color || s.Clipped[k] {
				continue
			}
			deviation += s.Weight * math.Abs(e.gain[k]-center)
			mass += s.Weight
		}
		if mass > 0 {
			spread = max(spread, deviation/mass)
		}
		p.WhiteBalance.Gains[k] = math.Exp(clamp(center, -limit, limit))
	}
	if spread > .25 {
		strength *= .25 / spread
		r.Confidence *= .25 / spread
		r.Warnings = append(r.Warnings, "regional color estimates disagree, reduced correction")
	}
	p.WhiteBalance.Blend = strength
	p.FilmFade.Blend *= strength
	p.ColorCast.Blend *= strength
	p.Vibrance.Amount *= strength
	if c.Region.Scene.LowKey && p.Exposure.EV > 0 {
		p.Exposure.EV *= .25
	}
}

// Pool similar components within an instance. Keep distinct colors separate.
func (r *SemanticReport) local(c SemanticRestorationConfig, regions []regionEvidence, i int) RestorationParameters {
	s := r.Regions[i]
	p := r.Global
	var gain rgb
	var weight [3]float64
	var exposure, toneWeight float64
	for j, e := range regions {
		t := r.Regions[j]
		if t.Rejection != "" || t.InstanceID != s.InstanceID || t.ClassName != s.ClassName {
			continue
		}
		var distance float64
		for k, v := range t.MeanLAB {
			distance += math.Pow(v-s.MeanLAB[k], 2)
		}
		if distance > 64 {
			continue
		}
		w := t.Weight
		if e.color {
			for k, v := range e.gain {
				if !t.Clipped[k] {
					gain[k] += w * v
					weight[k] += w
				}
			}
		}
		if e.tone {
			exposure += w * e.ev
			toneWeight += w
		}
	}
	limits := c.Global.limits()
	lambda := .12 + .6*(1-s.Confidence) + .2*(1-s.Reliability) + min(.2, 4*s.Noise)
	clamped := false
	adjust := func(base, weighted, w, strength, delta, limit float64) float64 {
		if w == 0 || delta == 0 {
			return base
		}
		raw := base + strength*(weighted-w*base)/(w+lambda)
		value := clamp(raw, max(-limit, base-delta), min(limit, base+delta))
		clamped = clamped || value != raw
		return value
	}
	strength := colorStrength(c.Region.Scene)
	if strings.Contains(strings.ToLower(s.ClassName), "skin") {
		strength *= .35
	}
	for k := range 3 {
		base := effectiveGain(r.Global, k)
		if s.Clipped[k] {
			p.WhiteBalance.Gains[k] = 1
			p.ColorCast.Gains[k], p.ColorCast.Offsets[k] = 1, 0
			p.FilmFade.Black[k], p.FilmFade.White[k] = 0, 1
			continue
		}
		p.WhiteBalance.Gains[k] = math.Exp(adjust(base, gain[k], weight[k], strength, c.MaxLocalDeviation, math.Log(limits.gain)))
	}
	p.WhiteBalance.Blend = 1
	tone := 1.
	if c.Region.Scene.LowKey {
		tone = .2
	}
	p.Exposure.EV = adjust(p.Exposure.EV, exposure, toneWeight, tone, c.MaxLocalEV, limits.ev)
	if clamped {
		r.Warnings = append(r.Warnings, fmt.Sprintf("region %d (%s): local correction clamped", i, s.ClassName))
	}
	return p
}
