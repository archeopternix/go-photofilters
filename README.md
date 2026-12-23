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

The library is MIT licensed. See the [implementation concept](docs/gophotofilters_concept_v1.0.md) for the full scope and recommended filter order.
