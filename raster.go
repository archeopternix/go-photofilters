package filters

import (
	"context"
	"fmt"
	"github.com/archeopternix/go-photofilters/preview"
	"golang.org/x/image/draw"
	"image"
	"math"
)

// QualityRotation uses Lanczos resampling for fine rotations.
// Exact turns use the library's integer indexing, including legacy canvas offsets.
type QualityRotation struct{ FittedRotation }

func (q QualityRotation) Apply(ctx context.Context, src image.Image) (Result, error) {
	if _, err := bounds(ctx, src); err != nil {
		return Result{}, err
	}
	if q.QuarterTurns < -2 || q.QuarterTurns > 2 || !inRange(q.AngleDegrees, -360, 360) {
		return Result{}, fmt.Errorf("invalid rotation")
	}
	raster, ok := src.(image.RGBA64Image)
	if !ok || math.Mod(q.AngleDegrees, 90) == 0 {
		return q.FittedRotation.Apply(ctx, src)
	}
	size := q.OutputSize(src.Bounds().Size())
	g := preview.NewGeometry(raster).Then(size, image.Rectangle{Max: size}, q.AngleDegrees+90*float64(q.QuarterTurns))
	dst, err := g.Render(ctx)
	return Result{Image: dst, Diagnostics: Diagnostics{Filter: "Rotate", Applied: true}}, err
}

// Resize limits the longer side without enlarging the source.
type Resize int

func (edge Resize) Apply(ctx context.Context, img image.Image) (Result, error) {
	if edge <= 0 {
		return Result{}, fmt.Errorf("invalid edge")
	}
	if _, err := bounds(ctx, img); err != nil {
		return Result{}, err
	}
	result := Scale(img, int(edge))
	return Result{Image: result, Diagnostics: Diagnostics{
		Filter: "resize", Applied: result.Bounds().Size() != img.Bounds().Size(),
	}}, ctx.Err()
}

func Scale(img image.Image, maxEdge int) *image.NRGBA64 {
	maxEdge = max(1, maxEdge)
	size := img.Bounds().Size()
	edge := max(size.X, size.Y)
	if edge <= maxEdge {
		dst := image.NewNRGBA64(image.Rectangle{Max: size})
		draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Src)
		return dst
	}
	dst := image.NewNRGBA64(image.Rect(0, 0, max(1, size.X*maxEdge/edge), max(1, size.Y*maxEdge/edge)))
	draw.BiLinear.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}
