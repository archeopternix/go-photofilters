# go-photofilters

A pure-Go library for restoring digitized slides, Photo CD images, and digital photographs. Filters accept decoded sRGB images and return independent, 16-bit sRGB `*image.NRGBA64` images. The caller handles decoding, encoding, file I/O, and color profile conversion.

## Usage

Use Go 1.24 or newer. Import the library as `filters` from `github.com/archeopternix/go-photofilters`.

```go
package restore

import (
    "context"
    "image"

    filters "github.com/archeopternix/go-photofilters"
)

func Restore(ctx context.Context, src image.Image) (filters.PipelineResult, error) {
    frame, err := filters.NewBlackFrame()
    if err != nil {
        return filters.PipelineResult{}, err
    }
    levels, err := filters.NewAutoLevels()
    if err != nil {
        return filters.PipelineResult{}, err
    }
    pipeline, err := filters.NewPipeline(frame, levels)
    if err != nil {
        return filters.PipelineResult{}, err
    }
    return pipeline.Apply(ctx, src)
}
```

Every filter constructor accepts zero arguments for defaults or one complete typed config. To change one setting, start with the corresponding `Default…Config()`. Manual-only adjustments default to identity. Automatic filters can return an unchanged copy and a warning when the image provides weak evidence. Pipelines use the caller's filter order, return per-step diagnostics, and stop on error or cancellation.

## Filters

| Purpose | Filters |
| --- | --- |
| Frame and geometry | BlackFrame, Crop, Rotate, Flip, Straighten |
| Optics | Vignette |
| Color restoration | WhiteBalance, ColorCast, FilmFade |
| Tone and finishing | AutoLevels, Exposure, Contrast, Gamma, Shadows, Highlights, Saturation, Vibrance, Sharpen |

`Analyze` reports sampled histograms, clipping counts, and luminance percentiles. Use `LinearSRGBToSRGB` before applying filters if the decoded source is already in linear sRGB. Corrections operate in linear light and preserve alpha. Geometry operations use zero-origin output bounds when they change the image. Select `ExpandCanvas` to preserve every pixel of a rectangular image rotated a quarter turn.

For optical correction, call `DetectBlackFrame` first and pass its interior rectangle to `VignetteConfig.AnalysisRegion`. Apply vignette correction on the original image, then crop. Use `EstimateVignette` for one image, `FlatFieldVignette` for a uniform reference, or `VignetteCalibrator` for incremental calibration from matching scans. Keep the crop and orientation consistent when reusing a calibrated profile. For linear input previously handled through the vignette-specific `LinearInput` option, use the shared conversion helper before filtering.

Each full-resolution result uses eight bytes per pixel, plus scratch space where needed. Analysis uses bounded area samples. Sharpening keeps a rolling window of scanlines. Automatic confidence scores are heuristic, and the correction thresholds should be evaluated on images from the target scanner or optical setup.

## Estimating edits without rendering

Use `EstimateTone` on an sRGB preview to obtain continuous exposure, contrast, shadow and highlight settings. It scans every opaque pixel and ignores clipped margins. Check `Applicable` before updating controls. Round only when converting to the editor's units.

```go
sample, ok, err := filters.EstimateNeutral(ctx, src, filters.NeutralForBalance)
if err != nil {
    return err
}
if ok {
    kelvin, tint := filters.EstimateWhiteBalance(sample)
    // Save these controls and use WhiteBalanceGains to configure manual processing.
    fmt.Println(kelvin, tint)
}
```

For additive corrections, use `NeutralForCast` and pass the sample to `EstimateColorCast` for linear RGB offsets. This mode requires closer agreement across the frame. Existing automatic filters retain their own confidence rules.

`EstimateStraighten` reports a corrective angle without rendering the rotated image. Save the angle for reproducible full-resolution output. `FittedRotation` performs expanded quarter turns followed by a fine rotation and an optional centered, aspect-preserving crop. Use its `OutputSize` method to predict dimensions.

Use `DetectScanFrame` for asymmetric, opaque black or grainy scan borders. It augments `DetectBlackFrame` with independent edge measurements. Apply `ScanCrop` to the measured rectangle for an optional inward margin before creating a crop filter.

## Local restoration and geometry

Use `EstimateResidualLAB` after global cast correction. `MeasureNoise` samples native pixels and provides `Denoise` and `Contrast` estimates. Apply `ResidualLAB`, `ChromaDenoise` and `CLAHE` independently or as pipeline stages. Skip an empty residual estimate.

`QualityRotation` uses Lanczos resampling for fine rotations on RGBA64Image sources. `Resize` limits the longer side. The `preview` subpackage provides composable geometry, flat-field correction and linear-light reduction.

## Masked blending

`NewMaskedBlend` takes one configuration with a global filter and optional layers. Each layer transforms the original source. Supply one Gray16 mask with the same bounds as the source per layer. Set confidence and opacity explicitly. Confidence gates the layer and opacity scales the mask. Overlapping weights above one are normalized in linear RGB.

```go
global, err := filters.NewExposure(filters.ExposureConfig{})
if err != nil {
    return filters.Result{}, err
}
lift, err := filters.NewExposure(filters.ExposureConfig{EV: 0.5})
if err != nil {
    return filters.Result{}, err
}
blend, err := filters.NewMaskedBlend(filters.MaskedBlendConfig{
    Global: global,
    Layers: []filters.MaskedLayer{
        {Name: "foreground", Mask: mask, Filter: lift, Confidence: 1, Opacity: 0.8},
    },
    Feather: filters.FeatherConfig{Method: filters.FeatherGuided},
})
if err != nil {
    return filters.Result{}, err
}
return blend.Apply(ctx, src)
```

The constructor copies masks and defaults the confidence threshold to 0.5. Feathering defaults to off. Distance feathering uses the full transition width as a fraction of the shorter side. Gaussian feathering uses three box passes. Guided feathering uses log luminance and falls back to distance feathering when the absolute change exceeds 25% of mask mass. Erosion excludes boundary pixels from estimation while preserving render coverage.

The compositor accumulates 256 rows at a time. Mask refinement uses additional full-frame buffers. Run `go test -bench BenchmarkMaskedBlend24MP -benchtime 1x -benchmem` to sample heap growth during an exposure blend without refinement.

## Applying a filter with or without a mask

Pass a nil mask to call `filter.Apply(ctx, src)` directly, including for geometry operations. Supply a Gray16 mask to preserve the original outside the selection.

```go
whole, err := filters.ApplyMasked(ctx, src, filter, nil)
if err != nil {
    return err
}
selected, err := filters.ApplyMasked(ctx, src, filter, mask)
```

The mask must match the source bounds, including the origin. Zero excludes a pixel and 65535 gives full coverage. Automatic estimates use selected pixels. With a mask, geometry operations are excluded. Both the helper and the compositor accept small selections, tone curves, HSL, presence, grain, creative vignette, noise reduction, residual LAB, chroma denoising and CLAHE. The helper also accepts sharpen and optical vignette. Neighborhood filters can allocate a full-size intermediate image.

## Semantic restoration

Supply your own class labels and masks. The library estimates a global correction and regularizes the regional white balance and exposure against it. Expected colors are optional and use linear sRGB in [0,1] or D65 Lab. A zero spread means the uncertainty is unknown. Use scene hints to preserve intentional warm light, monochrome images or low-key lighting.

```go
cfg := filters.DefaultSemanticRestorationConfig()
cfg.Region.Regions = []filters.SemanticRegion{
    {
        ClassName: "reference card", Mask: card, Confidence: 0.95,
        ExpectedColor: &filters.ColorExpectation{
            Space: "linear_rgb", Mean: [3]float64{0.18, 0.18, 0.18},
        },
    },
}
restore, err := filters.NewSemanticRestoration(cfg)
if err != nil {
    return filters.Result{}, err
}
report, err := restore.Estimate(ctx, src)
if err != nil {
    return filters.Result{}, err
}
plan, err := filters.NewMaskedBlend(report.Plan)
if err != nil {
    return filters.Result{}, err
}
return plan.Apply(ctx, src)
```

Call `restore.Apply(ctx, src)` directly when you do not need a report. The report includes regional support, confidence, clipping, reliability, weights, rejection reasons and manual settings. A plan can be reused on images with identical bounds and aligned content. If no region qualifies, the global restoration runs alone.

Defaults use guided feathering, one pixel of analysis erosion, a class share cap of 0.25, a local log-gain limit of 0.25 and an exposure limit of 0.6 EV. These estimates are heuristic. Review the report and output before batch processing.

The library is MIT licensed. See the [implementation concept](docs/gophotofilters_concept_v1.0.md) for the full scope and recommended filter order.
