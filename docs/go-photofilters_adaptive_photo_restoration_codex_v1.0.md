# Adaptive Photo Restoration — CODEX Implementation Specification

**Version:** 1.0 | **Date:** 2026-12-11 | **Target:** `github.com/archeopternix/go-photofilters` | **Package:** `filters` | **Status:** implementation design, not implemented

## 1. Mission and mandatory architectural decisions

Implement an adaptive restoration filter for digitized positive film, Photo CD images, scanned prints and digital photographs with underexposure, orange/red/yellow casts, unequal dye fading and weak contrast. Preserve photographic content, texture and plausible original colors. Use deterministic classical processing first; allow assisted/manual tuning of the same parameters. Do not generate or replace image content.

Extend the existing root Go package. Do not create a second filter framework, registry, separate Go module, image abstraction, generic plugin architecture, GUI, CLI, decoder, file writer, AI service or workflow engine. Existing public APIs and behavior must remain compatible. The library remains pure Go, MIT licensed, offline and usable independently of `pcdgopng` and `goyui`. No CGO, Python, external executables, network requests or mandatory model runtime. Retain the repository's Go 1.24 minimum unless the maintainer explicitly authorizes a change. Use concrete value types, short functions and minimal dependencies; prefer the standard library and already installed Gonum. Do not add a dependency for basic LAB math, small kernels or bounded optimization.

### 1.1 Reviewed source baseline

Repository `main` inspected on 2026-12-11; observed branch head `b8e41b9f4922acc7c6a2f29d03869ea12065228b`. Before editing, inspect the actual working tree and any `AGENTS.md` instructions. If the branch has advanced, reconcile this design with the real API rather than overwriting newer functionality. The source files below were retrieved from `main`, not a locally compiled checkout.

- [filter.go](https://github.com/archeopternix/go-photofilters/blob/main/filter.go): `Filter`, `Result`, `Diagnostics`, `Mode`, `Protection`, validation, ownership, cancellation and copying helpers.
- [pipeline.go](https://github.com/archeopternix/go-photofilters/blob/main/pipeline.go): ordered `NewPipeline(...Filter)` and `Pipeline.Apply` with per-step diagnostics.
- [analysis.go](https://github.com/archeopternix/go-photofilters/blob/main/analysis.go): `Analyze`, `AnalysisOptions`, `sampleImage`, `quantile`, `median`.
- [color.go](https://github.com/archeopternix/go-photofilters/blob/main/color.go): `rgb`, `linearPixel`, `straightAt`, sRGB transfer functions, `mapPixels`, gamut-aware luminance and gain operations.
- [whitebalance.go](https://github.com/archeopternix/go-photofilters/blob/main/whitebalance.go), [colorcast.go](https://github.com/archeopternix/go-photofilters/blob/main/colorcast.go), [filmfade.go](https://github.com/archeopternix/go-photofilters/blob/main/filmfade.go): existing color correction.
- [tone.go](https://github.com/archeopternix/go-photofilters/blob/main/tone.go), [saturation.go](https://github.com/archeopternix/go-photofilters/blob/main/saturation.go): existing exposure, tone and chroma operations.
- [frame.go](https://github.com/archeopternix/go-photofilters/blob/main/frame.go), [vignette.go](https://github.com/archeopternix/go-photofilters/blob/main/vignette.go): frame estimation and optical correction.
- [README.md](https://github.com/archeopternix/go-photofilters/blob/main/README.md), [go.mod](https://github.com/archeopternix/go-photofilters/blob/main/go.mod): decoded sRGB input, NRGBA64 output, caller-owned I/O and profile conversion; Go 1.24.0, gift v0.2.0 and Gonum v0.17.0.

## 2. Current capability and implementation gap

| Existing capability | Actual behavior / limitation | Required change |
|---|---|---|
| `WhiteBalance` | Neutral midtones; `neutralEvidence` rejects strong warm hues, luminance below .08, and insufficient distributed neutral evidence. | Retain conservative behavior; add restoration-specific multi-hypothesis estimation for degraded photos. |
| `ColorCast` | Automatic additive bias uses the same neutral evidence; manual gains and offsets are already supported. | Reuse explicit manual settings; avoid redundant white balance and cast gains. |
| `FilmFade` | Automatic monotone per-channel stretch; requires neutral and colorful detail, minimum span .16, and other confidence guards. | Estimate bounded explicit endpoints when supported; never force endpoint equalization. |
| `AutoLevels` | Robust luminance quantiles .005/.995; ignores near-black and clipped samples via `sampledLuminance`. | Use existing curve with robust restoration-aware endpoints, limited slope and blend. |
| `Exposure` | Manual EV; auto declines median below .035 or weak span; protected highlight shoulder. | Estimate exposure from dark but usable samples and apply bounded manual EV. |
| `Shadows`, `Highlights`, `Gamma`, `Contrast` | Existing luminance mappings; shadows amount up to 1 is relatively mild. | Reuse where justified; avoid stacking all brightness corrections. |
| `Vibrance`, `Saturation` | Existing linear-luminance chroma adjustment; no semantic skin detection. | Use modest vibrance with optional heuristic warm-color guard. |
| `Analyze` | Bounded alpha-weighted area samples, 256 linear-light bins and luminance percentiles. | Reuse `sampleImage` for joint statistics; add private restoration metrics only. |
| `DetectBlackFrame`, `Vignette` | Existing geometry/optical functionality. | Exclude frame from analysis; keep crop and vignette explicit external filters. |
| `Filter`, `Pipeline` | Synchronous composable operations, no registry. | Add one filter using these exact contracts. |
| Local contrast / chroma denoise | No dedicated CLAHE, Retinex or chroma denoise file in reviewed root. | Add only if staged quality evaluation warrants it; no placeholder features. |

**Key design:** the primary improvement is a joint estimator of plausible manual settings, not a second implementation of every color filter. Simply chaining all existing automatic filters is insufficient for the hardest images because their conservative guards can all decline the same input.

## 3. Scope and delivery phases

- **Phase A (required):** adaptive color and exposure analysis, bounded multi-estimator white balance, supported film fade correction, tone recovery, confidence gating, deterministic preview selection, manual mode, public typed configuration and report, pipeline integration.
- **Phase B (required after A quality gate):** edge-preserving chroma denoise, optional luminance-only CLAHE, residual LAB correction with tonal weighting. Implement as small reusable operations, expose independent filter types only if there is an actual standalone use case. These operations remain off by default until calibrated.
- **Phase C (optional):** multiscale luminance Retinex, film-roll calibration, optional external AI-assisted parameter proposals. No model dependencies in the core. Phase C must not block A/B.

## 4. Public API contract

### 4.1 Existing contract (unchanged)

```go
// Existing types; do not redeclare.
type Filter interface {
    Apply(context.Context, image.Image) (Result, error)
}
type Result struct {
    Image       *image.NRGBA64
    Diagnostics Diagnostics
}
type Diagnostics struct {
    Filter       string
    Applied      bool
    Confidence   *float64
    Warnings     []string
    Crop         *image.Rectangle
    AngleDegrees *float64
}
```

Keep `Pipeline`, `PipelineResult`, `NewPipeline`, `Analyze`, `Mode` (`Manual`, `Auto`) and `Protection` (`ProtectGamut`, `ClipGamut`) intact. Do not add a method to `Filter` or change `Result` / `Diagnostics` to support the new feature.

### 4.2 Proposed additive API (new symbols)

```go
type RestorationPreset uint8

const (
    RestorationNatural RestorationPreset = iota
    RestorationConservative
    RestorationStrong
)

type RestorationConfig struct {
    Mode            Mode
    Preset          RestorationPreset
    Strength        float64         // [0,1], default 1
    MinConfidence   float64         // [0,1], default .65
    MaxColorGain    float64         // [1,4], default 2
    MaxExposureEV   float64         // [0,5], default 2
    MaxSampleEdge   int             // [1,1024], default 512
    AnalysisRegion  image.Rectangle // empty = full image
    ExcludeFrame    bool            // default true
    Protection      Protection      // default ProtectGamut
    Manual          RestorationParameters
}

type RestorationParameters struct {
    WhiteBalance WhiteBalanceConfig
    FilmFade     FilmFadeConfig
    ColorCast    ColorCastConfig
    Levels       AutoLevelsConfig
    Exposure     ExposureConfig
    Gamma        GammaConfig
    Shadows      ShadowsConfig
    Highlights   HighlightsConfig
    Vibrance     VibranceConfig
}

type RestorationReport struct {
    Parameters      RestorationParameters // validated, explicit manual settings
    Region          image.Rectangle
    Confidence      float64             // heuristic, not probability
    ColorConfidence float64
    ToneConfidence  float64
    Before, After   Analysis            // sampled; after = selected preview
    Warnings        []string
}

type Restoration struct { config RestorationConfig }

func DefaultRestorationConfig() RestorationConfig
func DefaultRestorationParameters() RestorationParameters
func NewRestoration(values ...RestorationConfig) (Restoration, error)
func (f Restoration) Config() RestorationConfig
func (f Restoration) Estimate(ctx context.Context, src image.Image) (RestorationReport, error)
func (f Restoration) Apply(ctx context.Context, src image.Image) (Result, error)

var _ Filter = Restoration{}
```

`Estimate` is an additional method on the concrete filter, not on `Filter`. In Auto mode it returns a reusable explicit correction plan. In Manual mode it evaluates the configured plan without choosing alternative parameters. `Apply` resolves a plan and renders; `Estimate` lets a caller show or edit that plan and then render with a new Manual instance. `Report.After` is a preview measurement, not a guarantee of full-resolution statistics. `Config` returns the input configuration, not the last estimated values. No mutable last-result state; a constructed filter may be reused concurrently with immutable source images.

Constructor convention: zero args = defaults; one = complete typed config; more = error via `configValue`. Start edits from defaults. Validate all settings and finite values using existing helpers and nested constructors; reject invalid enum values, invalid manual configurations and non-Manual nested modes. Validate even inactive manual settings so configuration errors are never hidden. Require a valid explicit region if nonzero; intersect with bounds using `regionWithin` and reject an empty intersection. Phase A exposes no phase-B fields until implemented.

### 4.3 Identity parameter initialization

`DefaultRestorationParameters` must use existing `Default...Config()` constructors and set explicit Manual modes on WhiteBalance, FilmFade, ColorCast, Levels, Exposure, Shadows, Highlights. WhiteBalance and ColorCast gains = `[1,1,1]`, offsets = zero; FilmFade black = zero and white = `[1,1,1]`; Levels black = 0, white = 1; Exposure EV = 0; Gamma = 1; Shadows/Highlights/Vibrance amounts = 0. Keep valid default thresholds and ancillary fields. Set blends to valid values (e.g. 1), with identity endpoints/gains. Propagate top-level protection to all plan stages in both modes. `Strength` is a final linear-light interpolation between source and full plan output, not an extra multiplier on every stage. Report parameters are unscaled; replay requires the same Strength and Protection. Strength=0 must return an exact independently owned copy without costly estimation in Apply. Default auto config uses Natural, strength 1, the bounds above and this identity manual plan.

### 4.4 Example of intended usage after implementation

```go
func RestorePhoto(ctx context.Context, src image.Image) (filters.Result, error) {
    cfg := filters.DefaultRestorationConfig()
    cfg.Preset = filters.RestorationNatural
    restoration, err := filters.NewRestoration(cfg)
    if err != nil { return filters.Result{}, err }
    return restoration.Apply(ctx, src)
}
```

Assisted use (e.g. future GUI):

```go
func PrepareManual(ctx context.Context, src image.Image) (filters.Restoration, error) {
    cfg := filters.DefaultRestorationConfig()
    auto, err := filters.NewRestoration(cfg)
    if err != nil { return filters.Restoration{}, err }
    report, err := auto.Estimate(ctx, src)
    if err != nil { return filters.Restoration{}, err }
    cfg.Mode = filters.Manual
    cfg.Manual = report.Parameters
    cfg.Manual.Exposure.EV = min(2, cfg.Manual.Exposure.EV + 0.2)
    return filters.NewRestoration(cfg)
}
```

The snippets above assume `context`, `image` and `filters "github.com/archeopternix/go-photofilters"` imports. New names are proposed, not already present in the repository.

Pipeline integration:

```go
func RestoreScan(ctx context.Context, src image.Image) (filters.PipelineResult, error) {
    frame, err := filters.NewBlackFrame()
    if err != nil { return filters.PipelineResult{}, err }
    restore, err := filters.NewRestoration()
    if err != nil { return filters.PipelineResult{}, err }
    p, err := filters.NewPipeline(frame, restore)
    if err != nil { return filters.PipelineResult{}, err }
    return p.Apply(ctx, src)
}
```

For vignette correction, follow the existing README: detect frame first; pass the interior to `VignetteConfig.AnalysisRegion`; correct original geometry; crop afterward; then restore color and tone. Do not secretly crop or correct vignette in Restoration. Geometry remains unchanged in all Restoration modes.

## 5. File organization

Keep the root `package filters` convention. Suggested minimum:

```text
restoration.go           # public types, defaults, constructor, Apply, Estimate
restoration_analysis.go  # sampled evidence, candidate estimators, confidence
restoration_optimize.go  # bounded candidate selection, scoring and rendering plan
restoration_local.go     # Phase B only, chroma denoise and local tone kernels
```

Modify `color.go`, `tone.go`, `whitebalance.go`, `colorcast.go`, `filmfade.go`, `saturation.go` only if extracting a shared private point transform removes duplication and preserves existing behavior. Do not duplicate their mathematical operations. Initially use the existing typed constructors and `NewPipeline` to evaluate explicit plans on previews. For full resolution either reuse that pipeline (16-bit intermediate boundaries) or, preferably, extract existing private point mappings and compose them into one `mapPixels` pass after equivalence review. Do not create both a production pipeline and an independent formula implementation. If shared extraction is not justified, retain sequential execution and document the cost. README and `docs/` should describe the new filter and examples.

## 6. Processing model and image invariants

```text
Decoded sRGB image.Image
  -> bounds / cancellation checks
  -> explicit analysis region or confident frame detection
  -> alpha-aware linear RGB area samples
  -> joint color / tone evidence
  -> bounded candidate plans (identity included)
  -> preview rendering, scoring, independent stage confidence gates
  -> selected explicit manual plan
  -> full-resolution point operations, optional local stages
  -> final linear-light strength blend and gamut protection
  -> independently owned *image.NRGBA64 + Diagnostics
```

- Reuse `straightAt`, `linear`, `rgb`, `linearPixel`, `decodeSRGB`, `encodeSRGB`, `mapPixels`, `finish`, `skip`, `bounds`, `regionWithin`, `sampleImage`, `quantile`, `unit`, `field` and `validateFinite` where appropriate.
- Input is already decoded sRGB. ICC conversion, negative inversion, raw film density conversion, orientation metadata, image codecs and export belong to the caller. Never double-decode linear input; caller may use `LinearSRGBToSRGB` as documented.
- Work in float64 per pixel (consistent with existing helpers), float32 scratch buffers where suitable, and NRGBA64 at API boundaries. No 8-bit intermediate. Preserve alpha exactly and retain hidden RGB of fully transparent pixels where representable by the input type. Nonzero source bounds must be preserved. Never mutate or alias input.
- Prefer fused point mappings for one full-resolution allocation; skip disabled operations. Do not build an unbounded pyramid or keep a full-resolution copy for each candidate.
- Apply analysis region only to estimation, not to the render area. Frame detection does not crop. If auto frame confidence is insufficient, use full bounds and report uncertainty. If a valid explicit region is supplied, use it instead of frame detection.
- Context cancellation must propagate as an error (wrap with `%w`); use periodic checks as in existing helpers, including during candidate loops and local processing. Return zero Result on failure, never partial output.

## 7. Image analysis and evidence

Reuse one bounded `sampleImage` grid for joint metrics; derive additional private statistics from its pixels rather than repeatedly scanning the full-resolution image. For preview materialization encode each sampled linear pixel to NRGBA64, retaining alpha and coordinate mapping. Full-resolution local analysis is optional only for noise calibration; use bounded native-resolution patches rather than a second full image buffer.

### 7.1 Metrics

- Luminance `Y=.2126R+.7152G+.0722B`; P01/P05/P50/P95/P99 and robust spans. Separate near-black, clipped and usable counts.
- Per-channel quantiles `.005,.01,.05,.5,.95,.99,.995`; use sorted usable samples, not only coarse public histograms. Do not confuse sRGB code value with linear-light value.
- Relative channel ratios and robust log chromaticity `log((R+eps)/(G+eps))`, `log((B+eps)/(G+eps))` with epsilon tied to the noise floor (initial .002 linear).
- Per-tile and per-tonal-band chromaticity medians and MAD; sample support, spatial diversity and disagreement. Use at least 4x4 tiles (merge for small images), shadow/midtone/highlight bands based on usable luminance quantiles.
- Gradient strength, edge-aware chroma noise estimate, fraction of nearly monochrome pixels and saturated warm pixels. Reject clipped channels, transparent pixels, untextured border candidates and samples below recoverable signal floor.
- Measure robust noise on near-flat native-resolution patches for Phase B; downsampled noise alone is not reliable. Use median absolute high-pass residuals with edge rejection. Treat weak blue-channel signal as uncertain, not as permission for arbitrary blue gain.

### 7.2 Severe orange-cast detection

Do not change existing `neutralEvidence` defaults globally. The restoration-specific estimator considers a wider luminance range (initial .012–.85, subject to signal floor) and estimates candidate chromaticity clusters without requiring raw pixels to be close to neutral. Evidence is not merely `R>G>B`: require repeated consistent bias across spatially separated, differently illuminated regions, credible texture or reflectance diversity, and enough usable samples. Use the existing neutral estimate as the highest-priority candidate when available. Allow warm-biased clusters as hypotheses only after evidence gates.

Reject or reduce confidence for sunset, tungsten-lit interior, skin-dominated portraits, brick walls, autumn foliage, sepia/monochrome, low-key and near-uniform scenes. Color statistics cannot identify an illuminant uniquely; these guards are heuristics, not semantic recognition. A single uniform orange scene is not evidence that it should become gray. In such cases tone-only recovery or manual assistance is preferable.

Initial minimum evidence for full color estimation: at least 64 usable sample cells, four populated spatial tiles, two tonal bands, and 24 credible neutral-like / candidate-cluster samples. Adjust for tiny images by returning identity or low confidence, not by inventing data. Treat these numbers as calibration defaults, not accuracy guarantees.

## 8. Color estimation and correction

### 8.1 Candidate white balance (multiplicative bias)

Generate a small number of deterministic hypotheses:

1. Identity (always).
2. Existing `neutralEvidence`-derived correction if supported.
3. Robust Gray World using trimmed means on usable samples; weaker prior.
4. Shades of Gray, p=4 or 6 (choose one initially), with saturated sample rejection.
5. Gray Edge, using first-order luminance-weighted channel gradients on the sampled grid, ignoring saturated/near-black edges. Use only if enough independent edges exist.
6. Robust warm-cluster correction using log-chromaticity medians and spatial/tonal consistency; weakest prior without external calibration.

For a candidate neutral reference `m=[mR,mG,mB]`, let `y=m.luminance()`, estimate `g_i=y/max(m_i,eps)`, normalize to preserve reference luminance, then constrain all gains to `[1/MaxColorGain, MaxColorGain]`. Use partial blend toward identity to handle uncertainty; check bounds again after normalization. For strict neutral evidence or a manual reference, gain may be stronger. For global-scene estimators without independent support, limit to conservative blend. Never divide by zero or boost a channel with no usable signal. Candidate gain vectors become `WhiteBalanceConfig{Mode: Manual, Gains: ..., Blend: ..., Protection: ...}` starting from existing defaults. Do not also use `ColorCast.Gains` for the same correction.

### 8.2 Film fade and channel range recovery

Use `FilmFade` for supported unequal channel compression, not as an unconditional per-channel auto-level operation. Measure channel endpoints after candidate WB on the same preview. Compare relative spans and tonal chromaticity; require consistent evidence beyond global darkness. Use explicit `FilmFadeConfig` in Manual mode and reuse existing `stretched` shoulder/toe mapping. Reject near-zero spans; use an initial minimum usable span .04 only with credible evidence, otherwise be more conservative. Limit effective middle slope `1+blend*(slope-1)` to MaxColorGain because existing FilmFade MaxGain is enforced only in Auto mode. Account for the actual `stretched` function and selected gamut policy. Bound total multiplicative gain across color stages, not just each stage independently. Keep identity for healthy channels where possible. If a channel has become flat or clipped, warn that lost information cannot be recovered; avoid synthesizing color.

### 8.3 Residual color cast

After WB and optional film fade, re-evaluate residual chromaticity on the corrected preview. Apply `ColorCast` in Manual mode with gains fixed to unity and small offsets estimated from credible neutral samples. Initial automatic offset cap .025 linear (smaller for noisy shadows). Manual mode of the existing ColorCast does not apply the Auto tonal weighting; therefore avoid global offsets that lift true black or crush near-black. Prefer no additive correction if shadow/highlight safety fails; Phase B can add a private tonal-weighted residual LAB operation instead. Do not apply both residual mechanisms to the same bias unless objective evaluation demonstrates incremental benefit.

### 8.4 LAB extension (Phase B)

Convert linear sRGB -> XYZ (D65) -> CIELAB with standard reference white `(0.95047,1,1.08883)`, using standard sRGB/XYZ matrices and CIE piecewise transform (`delta=6/29`). Inverse conversion returns linear RGB. For credible residual neutral clusters, estimate a*/b* offsets per tonal band, interpolate smoothly by L*, and reduce offsets near black/white and saturated pixels. Preserve L* during chroma-only correction; avoid arbitrary global orange removal. Use a smooth warm-hue/skin-like chroma guard only as a heuristic, not face detection; do not protect the actual measured cast from correction. For out-of-gamut LAB results, reduce chroma along constant L*/hue using bounded binary search before final encode. Do not add LAB parameters to the API until implemented; add typed `ResidualLABConfig` and validated optional parameter fields in Phase B. Limit starting offset magnitudes (e.g. 8 a*, 12 b*) and calibrate with real scans. If no credible residual evidence, disable the stage.

## 9. Exposure, tone and finishing

Estimate tone independently of color confidence. Recompute luminance on the selected color-corrected preview (not stale source stats). Preserve low-key imagery by requiring evidence of underexposure beyond low median alone: compressed upper percentiles, useful signal span, sufficient texture and limited clipping. Do not target a single median for all images.

### 9.1 Levels and exposure

1. Optional `AutoLevels` Manual mapping from bounded robust luminance endpoints. Default lower/upper quantiles .005/.995. Preserve detail outside endpoints through `stretched`. Do not stretch a flat, noisy image. Limit effective slope (initial 2x Natural) by reducing Blend. For dark images prefer exposure over simultaneously aggressive levels.
2. Exposure candidate `EV=clamp(log2(targetMedian/max(median,eps)),0,MaxExposureEV)` with a soft target interval, typically .12–.22 linear, chosen by image statistics. Sample candidate fractions 0, .5 and 1 of proposed EV, plus a small neighboring EV when needed. Use existing Manual `Exposure` with `ProtectGamut` shoulder. Do not darken underexposed photos automatically by default; only manual negative EV or an explicitly supported future overexposure mode.
3. If highlights are already bright, prefer limited gamma/shadow lift over global EV. Gamma uses the existing convention `Y^(1/gamma)`; initial auto gamma 1–1.35 Natural. `Shadows` existing mapping preserves black; amount initial 0–.5, threshold .25. Use one primary tone correction with small residual adjustment, not EV+gamma+levels at full strength.
4. `Highlights` may compress surviving bright detail if needed; cannot reconstruct clipped data. Use existing manual threshold/amount, conservative amounts. Do not unnecessarily darken whites.
5. Optional modest `Vibrance`, initial 0–.15 Natural, applied after color and tone. Avoid uniform saturation increase on severe casts, monochrome images or low-confidence color. Never apply sharpening by default; existing Sharpen remains an external pipeline stage.

All settings must be valid via existing typed constructors. Reuse existing `withLuminance` and gamut protection. Do not introduce a separate public exposure/tone filter for functionality already implemented.

## 10. Candidate optimization and safeguards

Use a deterministic bounded coordinate search, not an unconstrained nonlinear solver. Gonum is already present for statistics; use its optimizer only if a measured benefit justifies the extra complexity. No random seeds or ML dependencies.

1. Build one preview (default longest edge 512; consider 256 for candidate evaluation, preserving area sampling semantics).
2. Rank white balance candidates and retain top two plus identity. Evaluate at most three correction strengths per nonidentity hypothesis.
3. For each retained color candidate, evaluate optional film fade and residual cast sequentially, including a no-op option; reject unsafe increments. Keep at most two viable plans.
4. Test levels/EV/gamma/shadow candidates in limited coordinate passes. Cache metrics for unchanged preview candidates. Re-evaluate the combined plan; avoid combinatorial explosion.
5. Hard cap 48 preview renders per Estimate (including identity/baselines); stop when gain in normalized score is < .005 or after two coordinate passes. Use deterministic tie-breaking: simpler plan, lower adjustment magnitude, then fixed order.
6. Apply independent confidence thresholds and fall back per stage. Include identity and tone-only plans as first-class outcomes. Prefer no change if improvement over baseline < .03 (initial threshold).

### 10.1 Objective function

Use an evidence-weighted score with normalized components in [0,1]. Starting weights:

| Term | Weight | Evaluation |
|---|---:|---|
| Supported neutral/cast improvement | .25 | Robust log-ratio residual on fixed credible patches, relative to source |
| Color plausibility | .20 | Cross-tile/band consistency and bounded hue/chroma displacement |
| Detail preservation | .15 | Robust gradients/edge ratios on aligned samples; avoid halo/texture collapse |
| Warm/skin-like color preservation | .10 | Low-weight heuristic on credible warm-color pixels, not semantic ground truth |
| Tone suitability | .15 | Robust midtone/highlight interval and dynamic span, not flat histogram |
| Clipping protection | .10 | Newly clipped channel samples and near-black crushing |
| Noise restraint | .05 | Chroma residual or estimated amplification in flat patches |

Renormalize weights only for available evidence; absence of neutral evidence is not a perfect neutral score. Keep patch masks fixed between compared variants to avoid selection bias. Add a regularization penalty proportional to absolute EV, log gains, offsets, gamma deviation and count of active stages. Treat skin-like terms as unavailable when no credible pixels exist. No-reference scores are heuristics, not proof of restoration accuracy.

Hard safety gates (initial tuning values): reject candidates with newly clipped samples exceeding 0.5 percentage points, significant loss of supported edge contrast (>15%), excessive noise amplification (>2x estimated chroma noise without denoise), or inversion of tonal ordering. Use near-clipping metrics in addition to exact endpoint counts; public `Analyze.Clipping` measures sample cells, not every full-resolution pixel. Track clipping on fixed source/preview positions. For severe underexposure permit conservative tone-only improvement despite low color confidence. Do not weaken safety gates just to force a visible change.

### 10.2 Confidence and diagnostics

Compute separate color and tone confidence from support, diversity, estimator agreement, signal quality and candidate improvement. Confidence is heuristic. Skip each uncertain stage independently; aggregate confidence conservatively (e.g. minimum of active stage confidences, zero if no evidence, distinguish healthy identity in warnings). Manual mode has no automatic confidence claim; `Diagnostics.Confidence=nil`. Report manual confidence fields as zero/not assessed and document this. In Auto `Diagnostics.Confidence` points to report aggregate. `Diagnostics.Filter="Restoration"`, `Crop=nil`, `AngleDegrees=nil`; `Applied` must reflect actual changed output pixels, not simply a selected nonidentity plan. Preserve relevant warnings (stable deterministic order), including low color confidence, insufficient signal, clipped channels, frame ambiguity and rejected candidates; avoid one warning per pixel or candidate. No error for an ordinary ambiguous photo; return an owned copy or safe partial correction.

## 11. Optional local restoration stages (Phase B/C)

### 11.1 Chroma denoise (Phase B)

Purpose: reduce amplified blue-channel noise and color speckling without removing film grain or fine luminance detail. Work on opponent chroma (e.g. linear RGB minus Y, or LAB a*/b*) with luminance as edge guide. Use a small joint bilateral neighborhood, initially radius 2 pixels, Gaussian spatial weights, range weights derived from luminance difference and robust noise estimate. Use alpha-weighted valid neighbors, renormalize; if no support, preserve source. For each pixel retain original luminance and blend only chroma with the filtered estimate, then use gamut protection. Avoid filtering across hard edges. Do not spatially filter transparent hidden RGB. Use a bounded row window; no per-pixel allocation. Evaluate at original resolution on sampled patches to select noise strength; do not infer native film grain from downsampled previews. Initially disabled in default configuration until calibrated; opt-in may use typed amount `[0,1]`, radius `[1,5]`, range sigma with explicit normalized units. A standalone `ChromaDenoise` filter may follow existing constructor/default/config conventions if reused by other callers.

### 11.2 CLAHE (Phase B)

Implement on normalized luminance only, never on RGB channels independently. Build alpha-aware tile histograms (initial 8x8 grid, 256 bins), limit each bin to a configurable multiple of mean bin occupancy (start at 2), redistribute excess deterministically, construct CDF maps, interpolate four neighboring tile mappings at pixel centers. Handle sparse/constant tiles with identity maps. Ensure tile spacing is defined relative to original image dimensions and min tile size; preview and full-resolution grids must align. Apply a bounded blend (initial .10–.25) and noise gate; preserve hue and gamut with `withLuminance`. Avoid halo, tile boundary seams and crushing shadow detail; disable for very noisy or already high-contrast photos. A standalone typed filter `CLAHE` is optional only if independently useful. Do not conflate ordinary global `Contrast` with CLAHE.

### 11.3 Multi-scale Retinex (Phase C)

Evaluate only if global tone recovery plus optional CLAHE demonstrably fails on uneven illumination. Prefer luminance-only multiscale Retinex to unguarded MSRCR: `R=mean_s(log(Y+eps)-log(G_s*Y+eps))`, where `G_s` is a normalized Gaussian surround, alpha-aware and boundary-reflected. Use three scales as fractions of image size; derive illumination correction by bounded contrast normalization, not an unrestricted per-channel reconstruction. Preserve black, limit luminance gain and blend with original. Use separable or validated box approximations, bounded memory and cancellation. Compare against vignette correction first; global Retinex is not a substitute for calibrated optical flat-field correction. Do not enable both Retinex and strong CLAHE by default. Keep off unless visual quality evaluation supports it.

## 12. Presets and user assistance

| Setting | Conservative | Natural (default) | Strong |
|---|---:|---:|---:|
| Default color gain cap | 1.4 | 2.0 | 3.0 |
| Default positive EV cap | 1.0 | 2.0 | 3.0 |
| Color blend upper bound | .50 | .80 | 1.0 |
| Tone gamma upper bound | 1.20 | 1.35 | 1.60 |
| Vibrance maximum | .08 | .15 | .25 |
| Minimum evidence floor | .75 | .65 | .65 |
| Local enhancement | off | off until calibrated | opt-in after Phase B |

These are initial internal preset limits, not measurements. Top-level explicit MaxColorGain and MaxExposureEV remain hard ceilings. Effective ceiling is the minimum of the explicit config cap and the preset cap. To obtain Strong's 3x/3EV ceiling, caller changes both preset and caps; changing only preset changes other behavior within the original caps. The minimum evidence threshold is the maximum of configured MinConfidence and preset floor. Strong must never disable ambiguity, clipping or noise guards.

Manual mode bypasses auto confidence/preset limits, uses explicitly validated nested filter configs, and still obeys top-level Strength, Protection and the repository's existing manual constructor ranges. Document that auto caps are not manual bounds. An identity plan remains valid. The core library must not depend on UI types or persistence.

Future caller-side UI can use Estimate, display warnings and a before/after preview, expose editable existing typed configs, then call NewRestoration in Manual mode. For preview consistency, estimate from the source or a stable analysis proxy and replay the same plan on the original instead of independently re-estimating on a GUI thumbnail. Reset to automatic means use the saved estimated plan; reset to original means Strength=0 or identity parameters. A neutral pipette can derive a manual gain vector from a user-selected source patch; reject clipped/near-black samples. Add a dedicated helper only when a consumer requires it. No UI implementation in this repository.

## 13. Future film-roll and AI-assisted correction (Phase C)

For matching scanner/film stock/processing, a caller may aggregate independently estimated parameters across diverse frames. Use robust medians of credible log gains and endpoint offsets, reject outliers and keep exposure image-specific. Never learn a common profile from unrelated scenes or from a single strongly warm frame. Apply a shared plan via Manual mode and provide image-specific overrides. If a batch-specific API becomes necessary, follow the existing incremental `VignetteCalibrator` style rather than creating a new orchestration framework.

An optional external AI assistant may receive a reduced preview, analysis/report and candidate comparison, then propose adjustments to the same `RestorationParameters` structure. The application is responsible for consent, model selection, data transfer, JSON mapping, timeout and validation. Model proposals are untrusted: validate finite values and allowed constructor ranges, reapply clipping/noise/quality checks or ask the user to confirm; never execute arbitrary generated Go code. Core filter requires no AI interface, network or credentials. Generative image editing and neural recolorization are explicitly outside this specification. Any future local ONNX-based transform must be a separate optional integration with independently evaluated original-content preservation.

## 14. Performance and error handling

- Default sampling grid at most 512x512, hard limit 1024x1024 as defined by existing `sampleEdge`. Account for the fact that area sampling visits source pixels; avoid a fresh full-resolution sample per candidate.
- Preview search must have a fixed render budget and release scratch images promptly. Retain only best and working candidate. Do not parallelize candidates with unbounded goroutines.
- Phase A aim for one full-resolution NRGBA64 output (8 bytes/pixel) plus bounded sample/scratch memory in fused path. A sequential pipeline fallback may allocate more; document measured peak and avoid retaining intermediate images. Strength blending should occur in the fused map where possible; sequential fallback needs one final blend pass with source and final output, preferably reusing owned final buffer.
- Use existing dimension validation; for any additional buffers perform checked multiplication against int limits before allocating. Never silently recover from an allocation panic as ordinary input validation.
- No global mutable cache, goroutine leaks or thread pool by default. If profiling justifies parallel rows, use bounded workers, cancellation, disjoint rows and deterministic diagnostics; maintain sequential baseline.
- Errors: invalid configuration, nil/empty input or context, invalid region, cancellation, invalid internally generated plan. Wrap underlying errors with operation context and `%w`. Invalid estimation candidates can be discarded during optimization with a clear warning; an unexpected implementation error must not be hidden as weak evidence.
- Existing `mapPixels` clips on encoding; preserve exact identity pixels by bypassing roundtrip when unchanged. For strength blending compare final quantized pixel against source, not internal stage diagnostics. Do not use global static RNG, reflection or map[string]any configs.

## 15. Implementation sequence for Codex

1. Read repository instructions and actual source; record any API divergence from the reviewed baseline. Verify existing package builds before modifying code.
2. Add public Restoration types, constructor, defaults, validation, identity/manual rendering using existing typed filters. Confirm it satisfies `Filter` and plugs into `NewPipeline` without changes.
3. Extract small private shared point operations only where necessary to avoid duplicate formulas and extra full-resolution allocations. Preserve existing individual filter behavior and existing API signatures. Validate the compiled manual plan against existing pipeline ordering. Document small quantization differences if fused implementation changes rounding versus sequential calls.
4. Add analysis-region handling and shared preview sampling. Use existing `DetectBlackFrame` and sample helpers. Add robust evidence statistics and per-stage confidence gates.
5. Implement deterministic candidate estimation and selection, starting with white balance, film fade, levels and exposure; add small residual stages only when justified. Include identity and tone-only candidates. Enforce all plan bounds.
6. Implement Estimate report, replay behavior and Apply diagnostics. For full-resolution render use the same mathematical transforms and stage order as preview. Analyze candidate after final Strength blend; source/after report stats must use the same analysis region and sample definition (or clearly identify the preview sampling coordinates). Reuse alpha/ownership/cancellation semantics.
7. Complete Phase A documentation and build validation. Inspect quality on real scans if available; otherwise disclose that photographic quality is unvalidated. Do not claim historical color fidelity from synthetic examples alone.
8. Implement Phase B only after Phase A is functional. Add minimal typed config for implemented local stages; update validation and report parameters. Separate local-stage order: after white balance/film fade/residual correction, denoise chroma before major exposure/shadow lift, then tone, optional CLAHE, vibrance, final strength blend. Local operation settings must replay deterministically and be resolution-aware. No automatic Phase B defaults until evaluated.
9. Keep Phase C optional; do not implement speculative infrastructure. Update README filter table, usage example and docs; no unrelated refactoring or dependency updates.

### 15.1 Validation commands

Run in the existing repository root with its declared Go toolchain:

```sh
gofmt -w <changed-go-files>
go build ./...
```

Also confirm pure-Go build (`CGO_ENABLED=0 go build ./...` on POSIX; set the environment variable appropriately on Windows). Run `go vet ./...` if consistent with project instructions. Do not add a new automated test suite unless explicitly requested by the maintainer; these acceptance scenarios are an implementation review checklist. If an existing validation suite is required by repository instructions, follow those instructions. Report actual commands and outcomes, not assumed success. Do not change go.mod unless required and justified. No source code was implemented or compiled as part of this design document.

## 16. Acceptance and quality review checklist

| Scenario | Required behavior |
|---|---|
| Dark orange cast with recoverable blue detail | Plausible reduction of cast, brighter useful midtones, highlight protection; no artificial blue clipping |
| Severe cast with almost absent blue | Bounded correction, explicit warning, no fabricated detail; may choose tone-only |
| Intentional sunset / tungsten lighting | Avoid destructive neutralization; conservative result or no-op |
| Warm portrait / skin-dominated scene | Avoid gray or cyan faces; manual assistance if ambiguous |
| Low-key / night photograph | Preserve intended darkness when evidence is weak |
| Neutral, well-exposed scan | Identity or minimal correction; no forced histogram equalization |
| Sepia / monochrome photo | Do not invent colors; preserve tonal character unless user explicitly adjusts |
| Scanner border | Excluded from estimation where detected; dimensions and bounds unchanged |
| Nonzero bounds / partially transparent pixels | Original bounds and alpha exactly preserved; no color halos around transparency |
| Fully transparent or uniform black image | Owned identity copy, relevant warning, no panic/NaN |
| 16-bit gradient and dark fine texture | No 8-bit intermediate or unnecessary clipping/banding |
| Strength=0 / Manual identity | Exact pixel equality with source as representable in NRGBA64; Applied=false, independent ownership |
| Invalid config / NaN / Inf / invalid region | Constructor or Apply returns clear error; no partial output |
| Context canceled during estimation or rendering | Context error preserved; no partial result |
| Same image/config repeated | Deterministic output and diagnostics |
| Estimated plan replayed in Manual | Same full-resolution output within stated quantization semantics, provided Strength/Protection and source match |
| Existing pipeline | NewRestoration accepted as Filter; existing operations remain compatible |
| Phase B noise/CLAHE | Reduced chroma speckles, no visible seams/halos, no unacceptable luminance detail loss |

Recommended manual evaluation corpus: diverse healthy control images plus genuinely degraded scans, including different film stocks, scanner settings, portraits, landscape, night, saturated scenes, monochrome and clipped originals. Where available, add synthetic known distortions of neutral reference photographs to measure recovery; use both visually evaluated real scans and controlled cases. Measure clipping increase, robust luminance and color residuals, runtime, memory and qualitative artifact counts. Do not publish a claimed accuracy target without a measured corpus.

## 17. Deliverables and definition of done

- A working `Restoration` concrete filter in the existing package with optional typed config, `Config`, `Estimate`, and synchronous `Apply` methods.
- A validated, deterministic explicit correction plan that reuses existing color and tone operations and can be replayed manually.
- Safe treatment of ambiguous dark/warm scenes, useful diagnostics, no hidden geometry changes, no input mutation, no 8-bit degradation.
- Existing public API unchanged; no second registry/framework or unnecessary dependency.
- README examples and updated filter list; implementation notes explain units, presets, confidence, replay semantics and limitations.
- Build validation results and concise list of changed files and decisions. Separate optional Phase B/C work from implemented capabilities; no empty stubs presented as finished filters.

## 18. Algorithm references for implementation

The repository source is authoritative for integration. The following are background references, not third-party code to copy. Recheck licenses before adopting external code or model weights.

- Finlayson and Trezzi, *Shades of Gray and Colour Constancy* (2004): Minkowski-norm illuminant estimation.
- van de Weijer, Gevers and Gijsenij, *Edge-Based Color Constancy*, IEEE Transactions on Image Processing (2007): gradient-based illuminant estimation.
- Zuiderveld, *Contrast Limited Adaptive Histogram Equalization*, Graphics Gems IV (1994): local histogram contrast.
- Jobson, Rahman and Woodell, *A Multiscale Retinex for Bridging the Gap Between Color Images and the Human Observation of Scenes*, IEEE Transactions on Image Processing (1997): multiscale illumination/reflectance processing.
- IEC 61966-2-1 sRGB and CIE 1976 L*a*b*: color conversion conventions; use existing repository sRGB helpers and D65 reference.

**Final engineering principle:** estimate cautiously, correct only when supported, reuse the existing filter mathematics, and make uncertainty visible. A convincing but invented color is not a successful historical restoration.
