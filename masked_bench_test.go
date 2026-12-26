package filters

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"runtime"
	"testing"
	"time"
)

// BenchmarkMaskedBlend24MP samples live heap during a manual exposure blend.
// Source, filter construction and the owned mask are excluded from the delta.
func BenchmarkMaskedBlend24MP(b *testing.B) {
	rect := image.Rect(10, 20, 6010, 4020)
	src := image.NewNRGBA64(rect)
	m := image.NewGray16(rect)
	for i := range m.Pix {
		m.Pix[i] = 255
	}
	for i := range src.Pix {
		src.Pix[i] = 100
	}
	global, _ := NewExposure(ExposureConfig{})
	local, err := NewExposure(ExposureConfig{EV: 1})
	if err != nil {
		b.Fatal(err)
	}
	f, err := NewMaskedBlend(MaskedBlendConfig{Global: global, Layers: []MaskedLayer{{Filter: local, Mask: m, Confidence: 1, Opacity: .7}}})
	if err != nil {
		b.Fatal(err)
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	stop := make(chan struct{})
	peak := make(chan uint64, 1)
	go func() {
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		high := base.HeapAlloc
		for {
			select {
			case <-stop:
				peak <- high
				return
			case <-ticker.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				high = max(high, stats.HeapAlloc)
			}
		}
	}()
	defer func() { close(stop); b.ReportMetric(float64(<-peak-base.HeapAlloc)/1e6, "MB-peak-heap-delta") }()
	for b.Loop() {
		out, err := f.Apply(context.Background(), src)
		if err != nil || !out.Diagnostics.Applied {
			b.Fatalf("blend: %v, %v", err, out.Diagnostics)
		}
	}
}

func BenchmarkMaskRefinement(b *testing.B) {
	rect := image.Rect(4, 8, 516, 520)
	src := image.NewNRGBA64(rect)
	m := image.NewGray16(rect)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			p := color.NRGBA64{R: 48000, A: 65535}
			if x < 260 {
				p = color.NRGBA64{G: 48000, A: 65535}
				m.SetGray16(x, y, color.Gray16{Y: 65535})
			}
			src.SetNRGBA64(x, y, p)
		}
	}
	global, _ := NewExposure(ExposureConfig{})
	local, err := NewRestoration()
	if err != nil {
		b.Fatal(err)
	}
	for i, name := range []string{"none", "gaussian", "distance", "guided"} {
		b.Run(name, func(b *testing.B) {
			f, err := NewMaskedBlend(MaskedBlendConfig{Global: global, Layers: []MaskedLayer{{Filter: local, Mask: m, Confidence: 1, Opacity: 1}}, Feather: FeatherConfig{Method: FeatherMethod(i), ClosePixels: 1}})
			if err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if _, err := f.Apply(context.Background(), src); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkSemanticRestoration compares estimating a plan with reusing it.
func BenchmarkSemanticRestoration(b *testing.B) {
	ctx := context.Background()
	rect := image.Rect(10, 20, 522, 340)
	src := image.NewNRGBA64(rect)
	sky, card := image.NewGray16(rect), image.NewGray16(rect)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			p := color.NRGBA64{R: uint16(15000 + 30*x), G: 34000, B: 45000, A: 65535}
			if y < 230 {
				sky.SetGray16(x, y, color.Gray16{Y: 65535})
			}
			if x < 85 && y > 200 {
				card.SetGray16(x, y, color.Gray16{Y: 65535})
				p = color.NRGBA64{R: 51000, G: 45000, B: 38000, A: 65535}
			}
			src.SetNRGBA64(x, y, p)
		}
	}
	cfg := DefaultSemanticRestorationConfig()
	cfg.Region.Regions = []SemanticRegion{
		{ClassName: "sky", Mask: sky, Confidence: .85},
		{ClassName: "card", Mask: card, Confidence: .99, ExpectedColor: &ColorExpectation{Space: "lab", Mean: [3]float64{80, 0, 0}}},
	}
	f, err := NewSemanticRestoration(cfg)
	if err != nil {
		b.Fatal(err)
	}
	report, err := f.Estimate(ctx, src)
	if err != nil {
		b.Fatal(err)
	}
	if len(report.Plan.Layers) != 2 {
		b.Fatal(report.Warnings)
	}
	plan, err := NewMaskedBlend(report.Plan)
	if err != nil {
		b.Fatal(err)
	}
	reference, err := plan.Apply(ctx, src)
	if err != nil {
		b.Fatal(err)
	}
	for _, item := range []struct {
		name string
		f    Filter
	}{{"estimate-and-render", f}, {"replay", plan}} {
		b.Run(item.name, func(b *testing.B) {
			var result Result
			for b.Loop() {
				result, err = item.f.Apply(ctx, src)
				if err != nil {
					b.Fatal(err)
				}
			}
			if !bytes.Equal(result.Image.Pix, reference.Image.Pix) {
				b.Fatal("replay changed output")
			}
		})
	}
}

// BenchmarkApplyMasked compares automatic, point and neighborhood filters
// on the same half-frame selection.
func BenchmarkApplyMasked(b *testing.B) {
	rect := image.Rect(4, 8, 516, 328)
	src := image.NewNRGBA64(rect)
	m := image.NewGray16(rect)
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			v := uint16(12000 + 90*x)
			src.SetNRGBA64(x, y, color.NRGBA64{R: v, G: v + 3000, B: v, A: 65535})
			if x < 260 {
				m.SetGray16(x, y, color.Gray16{Y: 65535})
			}
		}
	}
	auto := DefaultExposureConfig()
	auto.Mode, auto.MinConfidence = Auto, 0
	exposure, err := NewExposure(auto)
	if err != nil {
		b.Fatal(err)
	}
	sharp, err := NewSharpen()
	if err != nil {
		b.Fatal(err)
	}
	for _, item := range []struct {
		name string
		f    Filter
	}{
		{"automatic", exposure}, {"presence", Presence{Clarity: .4}}, {"clahe", CLAHE(.2)}, {"sharpen", sharp},
	} {
		b.Run(item.name, func(b *testing.B) {
			var result Result
			for b.Loop() {
				result, err = ApplyMasked(context.Background(), src, item.f, m)
				if err != nil {
					b.Fatal(err)
				}
			}
			if result.Image.NRGBA64At(260, 100) != src.NRGBA64At(260, 100) {
				b.Fatal("unselected pixel changed")
			}
		})
	}
}
