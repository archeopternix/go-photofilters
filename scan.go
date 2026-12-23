package filters

import (
	"context"
	"image"
)

// DetectScanFrame prefers exact opaque black borders. Statistical detection also
// handles scanned frames with grain or uneven illumination.
func DetectScanFrame(ctx context.Context, src image.Image) (FrameEstimate, error) {
	cfg := DefaultBlackFrameConfig()
	cfg.Safety = 0
	cfg.DetectGray = false
	estimate, err := DetectBlackFrame(ctx, src, cfg)
	if err != nil {
		return estimate, err
	}
	b := src.Bounds()
	// A flat interior supplies no texture for the statistical detector.
	// Stop at the first non-black pixel, rejecting unbounded dark areas.
	edge := func(start, along, in image.Point, length, depth int) int {
		for n := 0; n <= depth/4; n++ {
			if ctx.Err() != nil {
				return 0
			}
			p := start.Add(in.Mul(n))
			for i := 0; i < length; i++ {
				r, g, b, a := scanPixel(src, p)
				if a != 65535 || r|g|b != 0 {
					return n
				}
				p = p.Add(along)
			}
		}
		return 0
	}
	x, y := image.Pt(1, 0), image.Pt(0, 1)
	r := estimate.Rect
	// Measure each edge independently, even when the estimate only
	// removed part of a solid border. Max is exclusive.
	if n := edge(b.Min, y, x, b.Dy(), b.Dx()); n > 0 {
		r.Min.X = b.Min.X + n
	}
	if n := edge(b.Min, x, y, b.Dx(), b.Dy()); n > 0 {
		r.Min.Y = b.Min.Y + n
	}
	if n := edge(image.Pt(b.Max.X-1, b.Min.Y), y, x.Mul(-1), b.Dy(), b.Dx()); n > 0 {
		r.Max.X = b.Max.X - n
	}
	if n := edge(image.Pt(b.Min.X, b.Max.Y-1), x, y.Mul(-1), b.Dx(), b.Dy()); n > 0 {
		r.Max.Y = b.Max.Y - n
	}
	// Extend partial estimates independently. A solid strip can be followed
	// by a wider, grainy band on just one side of a scan.
	r.Min.X = max(r.Min.X, b.Min.X+darkBand(ctx, src, b.Min, y, x, b.Dy(), b.Dx()))
	r.Min.Y = max(r.Min.Y, b.Min.Y+darkBand(ctx, src, b.Min, x, y, b.Dx(), b.Dy()))
	r.Max.X = min(r.Max.X, b.Max.X-darkBand(ctx, src, image.Pt(b.Max.X-1, b.Min.Y), y, x.Mul(-1), b.Dy(), b.Dx()))
	r.Max.Y = min(r.Max.Y, b.Max.Y-darkBand(ctx, src, image.Pt(b.Min.X, b.Max.Y-1), x, y.Mul(-1), b.Dx(), b.Dy()))
	if r.Empty() {
		r = b
	}
	if r != estimate.Rect {
		estimate.Rect = r
		estimate.Warnings = nil
		if estimate.Confidence == 0 {
			estimate.Confidence = 1
		}
	}
	return estimate, ctx.Err()
}

// Only opaque samples are used, so premultiplication is irrelevant.
func scanPixel(src image.Image, p image.Point) (uint32, uint32, uint32, uint32) {
	if im, ok := src.(*image.RGBA); ok {
		return im.RGBAAt(p.X, p.Y).RGBA()
	}
	c := straightAt(src, p.X, p.Y)
	return uint32(c.R), uint32(c.G), uint32(c.B), uint32(c.A)
}

// Follow a fairly uniform dark band until two consecutive lines show
// picture content. Percentiles tolerate dust and a few bright scratches.
func darkBand(ctx context.Context, src image.Image, start, along, in image.Point, length, depth int) int {
	margin := length / 10
	step := max(1, length/512)
	limit, transition := 0, -1
	for n := 0; n <= depth/4; n++ {
		if ctx.Err() != nil {
			return 0
		}
		var hist [256]int
		count := 0
		p := start.Add(in.Mul(n)).Add(along.Mul(margin))
		for i := margin; i < length-margin; i += step {
			r, g, b, a := scanPixel(src, p)
			if a != 65535 {
				return 0
			}
			hist[(r+2*g+b)/(4*257)]++
			count++
			p = p.Add(along.Mul(step))
		}
		percentile := func(percent int) int {
			total := 0
			for v, n := range hist {
				total += n
				if total*100 >= count*percent {
					return v
				}
			}
			return 255
		}
		mid, upper := percentile(50), percentile(80)
		if n == 0 {
			if mid > 52 || upper > 64 || upper-percentile(20) > 32 {
				return 0
			}
			limit = min(70, max(28, mid+23))
		}
		if upper > limit || mid > limit-6 || upper-percentile(20) > 36 {
			if transition < 0 {
				transition = n
				continue
			}
			if transition == 0 {
				return 0
			}
			return transition
		}
		transition = -1
	}
	return 0
}

// ScanCrop leaves a small safety margin on detected edges. Keep the
// measured boundary itself available for diagnostics.
func ScanCrop(r, b image.Rectangle) image.Rectangle {
	margin := min(4, max(2, min(b.Dx(), b.Dy())/500))
	crop := r
	if r.Min.X > b.Min.X {
		crop.Min.X += margin
	}
	if r.Min.Y > b.Min.Y {
		crop.Min.Y += margin
	}
	if r.Max.X < b.Max.X {
		crop.Max.X -= margin
	}
	if r.Max.Y < b.Max.Y {
		crop.Max.Y -= margin
	}
	if crop.Empty() {
		return r
	}
	return crop
}
