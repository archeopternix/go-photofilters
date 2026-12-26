package preview

import (
	"context"
	"image"
	"image/png"
	"math"
	"os"
	"testing"
)

func BenchmarkRotationQuality(b *testing.B) {
	path := os.Getenv("ROTATION_BENCH_PNG")
	if path == "" {
		b.Skip("set ROTATION_BENCH_PNG to a source image")
	}
	f, e := os.Open(path)
	if e != nil {
		b.Fatal(e)
	}
	defer f.Close()
	im, e := png.Decode(f)
	if e != nil {
		b.Fatal(e)
	}
	crop := im.Bounds().Inset(10)
	for i, k := range []*kernel{nil, nil, weights(2), lanczos} {
		name := []string{"original", "bilinear", "catmull-rom", "lanczos3"}[i]
		angle := .7
		if i == 0 {
			angle = 0
		}
		reg := RotatedRegion(im.(image.RGBA64Image), im.Bounds().Size(), crop, angle).(*rotatedRegion)
		reg.kernel = k
		b.Run(name, func(b *testing.B) {
			var dst *image.NRGBA64
			var err error
			for b.Loop() {
				dst, err = (Geometry{region: *reg}).Render(context.Background())
				if err != nil {
					b.Fatal(err)
				}
			}
			var energy float64
			for y := 1; y < crop.Dy()-1; y++ {
				for x := 1; x < crop.Dx()-1; x++ {
					g := func(x, y int) float64 { return float64(dst.RGBA64At(x, y).G) / 257 }
					energy += math.Pow(4*g(x, y)-g(x+1, y)-g(x-1, y)-g(x, y-1)-g(x, y+1), 2)
				}
			}
			b.ReportMetric(math.Sqrt(energy/float64((crop.Dx()-2)*(crop.Dy()-2))), "Laplacian-RMS")
		})
	}
}
