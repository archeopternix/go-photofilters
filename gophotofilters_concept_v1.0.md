# gophotofilters — Pure-Go photographic restoration filters

Version 1.0 | English implementation specification for Codex | Stage 1: headless library

## 1. Objective and scope

Build a distinct, reusable Go module for restoring digitized slides, Kodak Photo CD images and ordinary digital photographs. Incorporate all core functionality specified in `govignette` V1.2. Each filter works standalone, with optional strongly typed configuration, and can participate in a deterministic pipeline. The module accepts decoded images and returns images; it does not read or write files, implement a CLI, decode Photo CD, encode PNG, contain GUI code or call external applications. Stage 2 will be a separate GoYUI frontend module; no frontend implementation belongs to Stage 1.

Use idiomatic Go, concrete types, minimal dependencies, interfaces only at the filter composition boundary, no reflection, no DI framework, no global mutable state, no CGO. Target the project's installed Go toolchain; verify its version rather than assuming a release exists. Proposed module path `github.com/archeopternix/gophotofilters` (confirm ownership/path before publication); MIT proposed. Do not copy GPL decoder code. Combined application distribution must satisfy decoder and dependency licenses.

### Scope

Very high: black frame removal, white balance, color cast removal, film color fading correction, auto levels. High: vignette (existing scope), exposure, shadows, highlights, saturation/vibrance, straightening, rotate/flip, contrast, gamma and adaptive sharpening. Crop is a necessary geometry primitive. Include histogram/statistical analysis as shared infrastructure, not an image-changing filter. Advanced dust/scratch restoration, denoising, JPEG deblocking, debanding, local contrast, lens distortion, chromatic aberration and AI are deferred. Sharpening remains in scope as a high-value finishing operation. No automatic EXIF orientation: the caller supplies orientation if known.

## 2. Public API and configuration contract

One root package; use a common generic constructor shape with zero or one config argument, typed per filter. This is a design convention, not a generic abstraction layer. Use a small interface to compose heterogeneous filters. Example declarations (implementation required):

```go
package gophotofilters

import (
    "context"
    "image"
)

type Filter interface {
    Apply(ctx context.Context, src image.Image) (Result, error)
}

type Result struct {
    Image *image.NRGBA64
    Diagnostics Diagnostics
}

type Diagnostics struct {
    Filter string
    Applied bool
    Confidence *float64 // nil if not estimated; heuristic, not probability
    Warnings []string
    Crop *image.Rectangle // source coordinates, when applicable
    AngleDegrees *float64 // when applicable
}

// Concrete value with private configuration; safe for concurrent calls.
type Vignette struct { /* private fields */ }
func NewVignette(config ...VignetteConfig) (Vignette, error)
func DefaultVignetteConfig() VignetteConfig
func (f Vignette) Apply(ctx context.Context, src image.Image) (Result, error)
func (f Vignette) Config() VignetteConfig

// Every filter follows this pattern, substituting its own concrete type.
func NewBlackFrame(config ...BlackFrameConfig) (BlackFrame, error)
func DefaultBlackFrameConfig() BlackFrameConfig
func (f BlackFrame) Apply(ctx context.Context, src image.Image) (Result, error)
func (f BlackFrame) Config() BlackFrameConfig
```

All constructors accept no argument for defaults or exactly one full config value. More than one is an error. Start with `DefaultXConfig()` and change desired fields; an explicit config is NOT merged with defaults. Zero is meaningful for EV, strength, angle, saturation and other fields. Do not use `map[string]any`, untyped options, reflection, or a generic union of all configs. Validate and deep-copy mutable fields at construction and on Config return. All configs are serializable plain data with stable field names; use JSON tags if useful. No persistence or YAML dependency in the core. Constructors are immutable after creation. Invalid ranges, NaN and Inf return descriptive errors. Every filter's `Apply` is synchronous, side-effect-free, never mutates the source, returns independent image storage including no-op cases, and checks cancellation before work and at bounded intervals. No partial result on error. Low confidence is a successful conservative no-op with warnings, not an error. No panic for ordinary invalid inputs. Nil context is invalid; reject nil/empty images and checked size overflows. Typed nil image pointers are outside the contract unless easily detected without reflection. Input image must not be modified concurrently by caller.

### Example usage

```go
f, err := filters.NewBlackFrame()
if err != nil { return err }
r, err := f.Apply(ctx, src)
if err != nil { return err }
// r.Image can be encoded as PNG by the caller.

cfg := filters.DefaultVignetteConfig()
cfg.Mode = filters.VignetteManual
cfg.Profile.Strength = 0.65
v, err := filters.NewVignette(cfg)
if err != nil { return err }
corrected, err := v.Apply(ctx, r.Image)
if err != nil { return err }
_ = corrected
```

The above examples illustrate API shape, not compiled code. Vignette after crop is suitable only when its profile is defined in cropped coordinates; normal optical workflow uses original coordinates as described below.

## 3. Pipeline and reusable analysis

```go
type Pipeline struct { /* private ordered filter slice */ }
type PipelineResult struct {
    Image *image.NRGBA64
    Steps []Diagnostics
}
func NewPipeline(filters ...Filter) (Pipeline, error)
func (p Pipeline) Apply(ctx context.Context, src image.Image) (PipelineResult, error)

type AnalysisOptions struct { MaxEdge int; Region image.Rectangle }
type Analysis struct {
    // typed histogram, percentiles, clipping counts, valid sample count
}
func DefaultAnalysisOptions() AnalysisOptions
func Analyze(ctx context.Context, src image.Image, opts ...AnalysisOptions) (Analysis, error)
```

Pipeline applies filters in supplied order; it never silently reorders or enables filters. An empty pipeline returns a copy. Fail fast with wrapped filter index/name; no partial output. Keep only current and next full-resolution image, not all intermediate images. Analysis region empty means full image; otherwise intersect with bounds and reject empty intersection. Analyze on bounded downsampled data (default max edge 512; no upscaling) or streaming histogram when exact full-image counts are needed. Document which statistics are sampled. Use linear Rec.709 luminance Y = .2126R + .7152G + .0722B. Exclude transparent pixels, clipped samples or invalid regions according to estimator; keep separate clipping counts. Use robust quantiles, medians and MAD. Reuse shared private functions rather than a heavyweight analysis engine. Do not cache statistics across image-changing filters unless explicitly proven valid.

### Recommended sequence (caller-controlled)

1. Detect frame on source, without cropping; estimate optical profile using valid interior only.
2. Apply vignette using original image coordinates and the interior analysis region; then crop detected frame.
3. Rotate/flip and straighten (if needed); avoid duplicate interpolation by using exact index mapping for right angles and at most one arbitrary-angle transform.
4. Correct film color fading, color cast and white balance only as needed; avoid automatic stacking of overlapping color estimators. Reanalyze after each enabled stage.
5. Exposure OR auto levels first; then selective shadows/highlights, contrast and gamma if needed. Avoid multiple aggressive global tone adjustments.
6. Saturation/vibrance; adaptive sharpening last.

For a calibrated scanner profile, do optical correction before geometry transformations. For a profile defined on cropped film coordinates, crop first and use that profile; never apply an untransformed grid after crop/rotation. A pure library pipeline does not automatically implement this planning; caller can run DetectBlackFrame and construct the explicit sequence. Do not apply a second crop if frame detection already supplied a Crop filter. Straightening may introduce corners; config defines keep canvas vs inscribed crop and padding explicitly.

## 4. Filter catalog and configurations

Naming convention: each row corresponds to `New<Name>(...<Name>Config) (<Name>, error)`, `Default<Name>Config()`, `Config()`, and `Apply()`. All amounts are finite. Ranges below are proposed conservative engineering defaults, not measured optimum. Configs use named enums rather than stringly typed mode flags. Auto means estimation during Apply; Manual means explicit values. Default constructors for manual-only adjustments use identity. Automatic defaults should skip weak evidence. No implicit application of every filter.

| Filter name | Default mode and config fields | Algorithm / behavior |
|---|---|---|
| BlackFrame | Auto; threshold .05 linear Y, coverage .95, max crop .15 per edge, min run 2 px, safety 1 px, min confidence .90, neutral-gray detection on, white detection off; optional explicit rectangle | Robust edge strips; details below |
| Crop | Full source; optional rectangle in absolute source coordinates | Validate rectangle is contained; copy to zero-origin output |
| Straighten | Auto, max angle 5°, min confidence .85, keep canvas, transparent fill; manual angle supported | Downsampled edge orientations / line support; conservative dominant horizon or consistent orthogonal evidence; arbitrary-angle interpolation |
| Rotate | 0°, keep canvas; configurable angle, canvas policy and fill | Exact index mapping at multiples of 90°, otherwise inverse mapped resampling |
| Flip | Horizontal=false, vertical=false | Exact index mapping, no interpolation |
| Vignette | Auto conservative; manual standard preset .5 strength; identity profile strength 0; see section 5 | Radial/elliptic or grid gain in linear RGB |
| WhiteBalance | Auto, max gain 1.5, blend .5, min confidence .8; manual RGB gains default 1 | Robust neutral candidate / gray-world with safeguards; common luminance normalization and channel gain limit |
| ColorCast | Auto, blend .5, max channel gain 1.5, min confidence .8; manual per-channel offsets/gains | Robust neutral sample chromatic bias, optional bounded shadow/midtone/highlight bias; not arbitrary temperature estimation |
| FilmFade | Auto conservative, blend .4, low/high quantiles .01/.99, max gain 1.5, min confidence .85; manual channel endpoints | Estimate channel-specific black/white endpoints, smooth bounded monotone channel curves; cannot reconstruct lost dyes |
| AutoLevels | Auto, black quantile .005, white .995, blend .7, min span .05; manual endpoints | Luminance-based robust endpoints; preserve hue and protect clipping |
| Exposure | Manual EV=0; auto target midtone .18, max auto abs EV 1, min confidence .8 | Linear RGB multiply by 2^EV; auto uses robust valid midtones; protect highlights |
| Contrast | Manual amount=0, pivot .18; auto bounded contrast, min confidence .8 | Monotone luminance curve around pivot, smooth toe/shoulder |
| Gamma | Manual gamma=1; supported range .2–5 | Explicit creative gamma on normalized linear luminance, not sRGB encoding |
| Shadows | Manual amount=0, threshold .25; optional auto, max amount .3 | Smooth luminance-dependent lift, weight fades to zero above threshold; protect noise |
| Highlights | Manual amount=0, threshold .70; optional auto, max amount .3 | Smooth shoulder compression on existing bright detail; cannot reconstruct clipped pixels |
| Saturation | Manual amount=0, range -1 to 1 | Chroma adjustment around luminance, -1 grayscale, +1 doubles chroma before gamut protection |
| Vibrance | Manual amount=0, range -1 to 1 | Weaker adjustment for already saturated pixels; no claims of skin detection |
| Sharpen | Auto conservative; manual radius .8 px, amount .4, threshold .01, halo limit .03 | Luminance unsharp mask with noise threshold, bounded overshoot and edge-aware attenuation |

All color/tone filters include a common typed highlight/gamut protection policy when relevant, default enabled. Geometry configs share typed canvas and interpolation policy where applicable. Do not expose irrelevant fields on other filters. Default config accessors are the sole source of truth for future GUI reset. Add typed enum constants and document units, valid ranges and default behavior in GoDoc. Suggested general bounds: blend [0,1], gains [.25,4] with per-filter auto cap, EV [-5,5], angle [-180,180], quantiles [0,1] with low < high, positive minimum span, confidence [0,1], sharpening radius (.1,10], amount [0,2]. Validate threshold and crop bounds; reject unsafe/inconsistent combinations instead of silently clamping configuration. Internal algorithm output may be clamped to documented safe ranges. Manual settings must not be overridden by auto estimators.

### 4.1 Black frame detection

```go
type FrameEstimate struct {
    Rect image.Rectangle
    Confidence float64
    Warnings []string
}
func DetectBlackFrame(ctx context.Context, src image.Image, cfg ...BlackFrameConfig) (FrameEstimate, error)
```

Scan inward independently from all four edges. Sample rows/columns with robust dark/neutral coverage, variance and continuity; require attachment to outer boundary and transition to textured or brighter content. Ignore small corner wedges and isolated dust. Estimate gray/white borders separately with neutral chroma and stable plateau evidence. Reject ambiguous naturally dark landscapes, night images, portraits and letterbox-like scene content; confidence is heuristic. Confirm proposed boundaries on original resolution, not solely downsampled image. Limit total crop per edge, require nonempty substantial interior, and apply safety margin only on detected edges. If confidence below threshold, return original rectangle and warning. Explicit manual rectangle bypasses detection but not validation. For default manual rectangle absent, return identity or reject inconsistent manual config; document chosen behavior (recommended reject). Do not stretch after crop. Geometry-changing output uses zero-origin bounds; diagnostics retain absolute source coordinates.

### 4.2 Color and tonal estimation

Neutral selection should combine low chroma, adequate brightness and local support, and avoid highlights, shadows, skin-like warm regions where feasible, and dominant single-color scenes. White balance targets neutral illuminant; color cast addresses residual chromatic bias; film fading uses channel range loss. These overlap: do not claim unique decomposition from one photograph. Strongly colored sunsets, underwater scenes and monochrome images should be preserved or flagged rather than forced neutral. Compare correction against identity; require sufficient sample support. For tonal mappings, compute target luminance then apply common RGB scaling with near-black handling and gamut protection. Maintain monotonic curves and avoid abrupt threshold transitions. For auto shadows/highlights require evidence of compressed but nonclipped detail; otherwise no-op. Sharpen in linear luminance, use Gaussian blur residual, threshold noise and clamp local overshoot, avoid applying to alpha. Estimate noise robustly from smooth regions; if noise dominates detail, skip or reduce amount. No invented detail.

## 5. Vignette integration (complete existing core scope)

Move or reuse existing `govignette` algorithms inside the module; do not maintain two divergent implementations. If existing code is already released, preserve its public API through a separately maintained thin compatibility adapter pointing at the new module, never through a dependency cycle. No GUI or CLI code migrated into core. Existing V1.2 design is the baseline; below defines its contract in the common API.

```go
type VignetteMode uint8
const (
    VignetteAuto VignetteMode = iota
    VignetteManual
    VignetteCalibrated // shared radial or flat-field profile
)
type VignetteProfile struct {
    CenterX, CenterY float64
    Aspect, Rotation float64 // ratio, degrees
    Strength, Exponent, MaxGain float64
    Grid *GainGrid
}
type GainGrid struct {
    Width, Height int
    Values [][3]float64 // row-major RGB gains
}
type VignetteConfig struct {
    Mode VignetteMode
    Profile VignetteProfile
    PreserveHighlights bool
    AnalysisRegion image.Rectangle
    SampleSize int
    MinConfidence float64
}
type VignetteEstimate struct {
    Profile VignetteProfile
    Confidence float64
    Warnings []string
    Accepted, Rejected int
}
type VignetteEstimateOptions struct {
    MaxGain float64
    SampleSize int
    AnalysisRegion image.Rectangle
}
func DefaultVignetteProfile() VignetteProfile // identity
func StandardVignetteConfig() VignetteConfig // manual strength .5
func DefaultVignetteEstimateOptions() VignetteEstimateOptions
func EstimateVignette(ctx context.Context, src image.Image, opts ...VignetteEstimateOptions) (VignetteEstimate, error)
func FlatFieldVignette(ctx context.Context, reference image.Image, opts ...VignetteEstimateOptions) (VignetteProfile, error)
func CalibrateVignette(ctx context.Context, images []image.Image, opts ...VignetteEstimateOptions) (VignetteEstimate, error)
type VignetteCalibrator struct { /* private bounded statistics */ }
func NewVignetteCalibrator(opts ...VignetteEstimateOptions) (*VignetteCalibrator, error)
func (c *VignetteCalibrator) Add(ctx context.Context, src image.Image) error
func (c *VignetteCalibrator) Result(ctx context.Context) (VignetteEstimate, error)
func (c *VignetteCalibrator) Reset()
```

DefaultVignetteConfig uses conservative auto mode, identity profile, max gain 3, 512 sample edge, min confidence .8, highlight protection on. Manual standard preset from old CLI/editor is separately available (strength .5); reset in future UI must explicitly choose standard preset vs safe auto defaults. Calibrated mode applies supplied profile without re-estimation; grid replaces radial model, not additive. Calibrator is sequential, bounded memory, does not retain source images. Convenience slice wrapper uses Add/Result. Calibration is a separate profile estimation operation, not a new filter interface; final application uses NewVignette and Apply like all others.

### 5.1 Radial and elliptical model

Center normalized [0,1], aspect positive, rotation degrees, strength >=0, exponent >0, max gain >=1. Use pixel centers with physical pixel aspect preserved. Rotate displacement about center, scale one axis by aspect, normalize radius by maximum transformed corner distance; handle single-pixel dimensions. Gain = min(MaxGain, 1 + Strength * r^Exponent). Multiply straight linear RGB. For grid, bilinearly interpolate normalized full-image coordinates, cap gain and reject malformed/nonpositive/nonfinite values. Grid geometry must match source crop/orientation. AnalysisRegion masks samples without changing radial coordinate origin. Preserve source bounds for optical correction. Highlight protection uses common gain scale if any channel would overflow, rather than independently clipping. Default identity center .5/.5, aspect 1, rotation 0, exponent 2, strength 0, max gain 3.

### 5.2 Automatic estimation and shared calibration

Downsample in linear light to a maximum edge of 512 using area averaging. Compute luminance Y=0.2126R+0.7152G+0.0722B. Mask transparent, near-black, saturated, clipped and strong-edge pixels. Estimate local log-luminance gradients in radial and tangential directions. Fit a bounded radial attenuation model log(Y observed) = log(Y scene) - log(G). Use robust loss and balanced angular/radial bins, with coarse initial candidate evaluation followed by Gonum Nelder-Mead refinement. Fit signed log-luminance gradient residuals against the predicted negative gradient of log gain, using a Huber loss with fixed robust scale and equalized spatial-bin weights. Fit the centered circular model first. Use a deterministic small set of initial candidates including identity; compare objective improvement against identity. For refinements, enforce parameter limits with bounded transformations or explicit finite penalties, and validate the returned profile. Do not optimize rotation for a circular model. Set finite function-evaluation and iteration budgets using optimize.Settings. Check context through optimize.Problem.Status (verify signature against pinned version) and before/after Minimize; return context error on cancellation. Reject nonfinite objective values and failed fits; a budget-limited result may be used only after explicit validity and improvement checks. Use `stat.Quantile(0.5, stat.LinInterp, sortedValues, nil)` for median and median absolute deviation on nonempty finite sorted slices; use slices.Sort before calling. The robust objective, gradient sampling, coverage checks and confidence logic remain domain-specific code, not functionality supplied by Gonum. Start with centered circular model; permit center/aspect variation only if support and improvement justify it. Penalize unnecessary parameters. Require adequate sample coverage across radial bins and quadrants. Confidence combines coverage, symmetry, fit improvement, and agreement between regions; it is not a calibrated probability. Return identity or a conservative profile with warnings when underdetermined. Do not assume dark corners imply vignette. Single-image estimation is inherently ambiguous.
Use 30–100 diverse images from a consistent digitization or optical setup as an initial recommendation, not a requirement. Add one image at a time, extract bounded summaries of log-gradient statistics by spatial and angular bins, then discard image references. Keep bounded robust histograms or quantile summaries, not full images. Weight images equally, reject insufficient-coverage images and flag incompatible aspect ratios, orientation, cropping or inconsistent estimated profiles. Fit shared model with the same Gonum objective on aggregate statistics (fixed spatial bins retain positions and signed gradient components) and report disagreement, accepted/rejected counts in warnings or diagnostics. Result is repeatable and does not modify state. Profiles are not universally valid across different lenses, apertures, crops or scanners. GUI groups sources manually; automatic clustering is outside V1. User must review preview before using estimated profiles. If diverse motifs are insufficient, batch estimation can still be biased.
Acquire a uniformly illuminated reference with the identical optical setup, crop, resolution mapping and color pipeline. Prefer unclipped, low-noise reference and optional averaged exposures prepared by caller. Remove high-frequency dust and noise using GIFT Median and GaussianBlur on bounded linear-light reference buffers; aggregate into 64x64 or smaller normalized grid. For each channel compute reference brightness from a robust central region and divide by local smoothed brightness. Normalize per channel to preserve central white balance; do not introduce a global white balance adjustment. Reject invalid/near-zero reference regions or interpolate only small isolated gaps with warnings at application level. Cap gain at MaxGain. Bilinearly interpolate at application resolution. A flat field cannot be acquired retrospectively from unrelated images. Grid must be aligned with source orientation and crop.

Incorporate the above single-image fitting, batch and flat-field algorithms into shared private analysis functions. Use the new type/function names and common color contract, not the old API names. Batch Result is repeatable and context-aware. Flat field profile is normalized to source geometry; record reference dimensions/orientation in caller-side metadata and reject incompatible use where known. For reference analysis, reject near-zero or saturated samples, avoid smoothing invalid values into valid regions, and report errors for significant invalid coverage. No automatic clustering required.

## 6. Color, precision, memory and concurrency

All public Apply inputs are assumed to be sRGB-encoded (straight color semantics obtained via image/color), all outputs sRGB `*image.NRGBA64`. This deliberately replaces the old vignette-specific LinearInput boolean to keep the uniform API unambiguous. For standalone linear input provide an explicit shared conversion helper `LinearSRGBToSRGB(ctx context.Context, src image.Image) (*image.NRGBA64, error)`; callers needing old LinearInput behavior use that helper first (with potential 16-bit rounding) or a documented compatibility adapter. No ICC handling in core; caller must transform other profiles into sRGB. Confirm Photo-CD decoder's actual encoding before integration. 16-bit output cannot recover lost source detail. Preserve alpha (geometry resampling uses alpha-weighted interpolation), handle zero alpha safely and avoid repeated premultiplication/unpremultiplication losses. Convert sRGB to linear using standard piecewise EOTF for optical, tone and color computations; inverse transform once per filter output. Keep calculations float64 or justified float32. Never silently use 8-bit intermediates. Repeated filters may round to 16-bit at stage boundaries; do not claim a fused float pipeline. Optimize only after measuring; shared private pixel loops may avoid duplicate code. Geometry preserves precision with verified 16-bit intermediates and linear-light interpolation; use transparent or configured fill. Non-geometric filters preserve image bounds; geometry outputs zero origin. A no-op returns an independent copy, preserving input sample values where representable. No arbitrary memory limit claimed; check allocations for overflow and document memory estimate (8 bytes/pixel per NRGBA64 image plus scratch buffers). Bound analysis buffers and use only current/next images in pipeline; optional bounded worker parallelism later if profiling justifies. Caller manages goroutines and file-level parallelism; no hidden unbounded worker pools. Library calls that cannot be interrupted must be bounded where practical; check cancellation before and after them.

## 7. Dependencies and implementation decisions

| Dependency | Use |
|---|---|
| Go standard library | image/color/math/context/errors/slices, typed configs, geometry copy, pixel loops, histograms, masks, sRGB conversion, gain grid |
| github.com/gohugoio/gift | Box downsampling, GaussianBlur, Median, convolution, geometric interpolation where precision verified; optional UnsharpMask baseline |
| gonum.org/v1/gonum/optimize | Bounded-by-transformation Nelder-Mead for vignette estimation; optional geometric fit if needed |
| gonum.org/v1/gonum/stat | Quantiles, robust summary statistics |

Reuse selected libraries from govignette V1.1/V1.2. Pin compatible tagged versions after checking APIs, transitive licenses and CGO-free build. Do not add a second overlapping image toolkit. GIFT `ColorFunc` lacks spatial coordinates; custom fused gain loop necessary. Use `gift.New`, `Bounds`, `Draw` into NRGBA64; verify internal precision and alpha behavior, use private fallback if a library path truncates or uses wrong color space. Downsample in linear light with alpha-aware area averaging; private image adapter or bounded sampler, not gamma-space average. Signed gradients need float storage, not unsigned image channels. GIFT rotation must be checked for coordinate convention, linear-light interpolation and bounds; otherwise implement inverse mapped interpolation or use standard Go helpers. Gonum objective and confidence remain own code; cap evaluations and check cancellation through supported optimizer status callback; verify exact signature against pinned version. Sort finite samples before Gonum quantiles. Do not claim automatic analysis is supplied by these libraries. `golang.org/x/image/draw` is optional for future frontend preview only, not a mandatory core dependency. No new dependency version or build was verified in this concept.

References: https://pkg.go.dev/github.com/gohugoio/gift ; https://pkg.go.dev/gonum.org/v1/gonum/optimize ; https://pkg.go.dev/gonum.org/v1/gonum/stat .

## 8. Repository structure

```text
gophotofilters/
  go.mod
  go.sum
  README.md
  LICENSE
  filter.go          # contract, result, shared validation
  pipeline.go
  analysis.go
  color.go           # shared linear conversion and gamut helpers
  frame.go
  geometry.go        # Crop, Rotate, Flip, Straighten
  vignette.go
  vignette_estimate.go
  vignette_calibrate.go
  whitebalance.go
  colorcast.go
  filmfade.go
  tone.go            # exposure, levels, contrast, gamma, shadows, highlights
  saturation.go      # saturation and vibrance
  sharpen.go
  docs/
    concept.md
```

One package; split files by related behavior, not by each tiny helper. No cmd/, ui/, frontend package, assets or codec imports in Stage 1. Avoid needless factory registries, plugin systems and abstraction around existing libraries. New filters require only their concrete type, typed config, constructor/default accessor and Apply; no changes to pipeline.

## 9. Stage 2 — separate GoYUI frontend (design boundary only)

Future module e.g. `gophotofilters-goyui` imports the headless module and GoYUI, never the reverse. Provide a generic PhotoEditor plus individually embeddable filter editors. Source and filtered preview side by side, synchronized zoom/pan, filter enable/disable, ordered pipeline, typed controls for all parameters, per-filter reset using DefaultXConfig, explicit standard presets, optional Auto actions, global Reset, Save and Cancel. Save returns full-resolution image and typed configuration to host; no implicit file writes. Cancel discards draft settings and pending work. Preview always starts from source, debounced, bounded resolution, cancellation of stale computations, latest-generation result only. Preview geometry parameters in source coordinates must be transformed consistently; verify full resolution output, especially pixel radius and crop. GUI uses explicit typed bindings and owns preset serialization, filter list and mode selection; no reflection metadata or UI dependencies required in core. Host application (e.g. pcdgopng) owns decoder, file selection, PNG export, batch execution, profile grouping, and format/color metadata. Existing CLI may be migrated separately to consume new library; CLI not part of this stage.

## 10. Implementation sequence and acceptance gates

1. Core API, immutable config handling, sRGB/NRGBA64 helpers, pipeline, statistics. Verify common contract on identity and nonzero bounds.
2. Geometry and black frame detection (high value for slides); validate against dark scenes and asymmetric borders.
3. Migrate radial/elliptic vignette, gain grid, flat-field, single-image estimator and incremental batch calibration. Maintain old behavior where compatible; document intentional API changes.
4. White balance, cast, film fading, levels and exposure; validate conservative automatic decisions.
5. Remaining tone, saturation/vibrance, sharpening and straightening; document operation order and limits.
6. Review API consistency and GoDoc, dependency versions, license and memory behavior. Run gofmt, go vet and `CGO_ENABLED=0 go build ./...` on supported targets. On Windows PowerShell use `$env:CGO_ENABLED='0'; go build ./...`. Do not add automated test files unless explicitly requested; acceptance scenarios below are specification for validation, not test implementation.

Acceptance scenarios: no-op identity within rounding tolerance; source never mutated; alpha, 8/16-bit gradients, grayscale, nonzero bounds, one-pixel dimensions; invalid configs rejected; cancellation produces no partial image; pipeline order deterministic, diagnostics match each stage, empty pipeline copies; black frame detects asymmetric edges and avoids naturally dark scenes; exact rotation/flip maps pixels losslessly; straighten refuses ambiguous angles; synthetic radial and elliptical fields restore expected brightness where unclipped; flat-field matches asymmetric reference; shared calibration bounded across hundreds of images, rejects incompatible geometry; highlight protection avoids uncontrolled clipping; color correction retains deliberately warm sunset and neutral grayscale where appropriate; monotone tone curves, no severe halos or excessive noise amplification; preview/full resolution consistency is a Stage 2 gate. Quantify empirical thresholds against representative original slides and photos before release; no accuracy or runtime guarantee until measured.

## 11. Decisions and limitations

This is a new unified headless module concept, not implemented software. The existing govignette V1.2 Markdown was used as source, with its GUI/CLI excluded and its core algorithms retained. Safe auto defaults and explicit manual identity defaults are chosen to avoid unexpectedly modifying images. Optional configuration uses zero-or-one typed variadic argument, not pointers or untyped maps. The common sRGB input contract intentionally changes the old LinearInput option; migration is explicitly documented. Automatic color and vignette estimation cannot uniquely distinguish scene intent from defects; use conservative confidence, warnings and manual override. Real original images, current repository implementation and dependency builds were not inspected or validated. Stage 2 is a boundary only, not a frontend implementation. Confirm module path, license, decoder color encoding and selected library versions before implementation.
