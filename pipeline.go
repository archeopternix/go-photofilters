package filters

import (
	"context"
	"fmt"
	"image"
	"slices"
)

// Pipeline applies its configured filters in order.
type Pipeline struct{ filters []Filter }

// PipelineResult contains the final image and diagnostics for every step.
type PipelineResult struct {
	Image *image.NRGBA64
	Steps []Diagnostics
}

// NewPipeline copies the ordered filter list and rejects nil entries.
func NewPipeline(filters ...Filter) (Pipeline, error) {
	for i, f := range filters {
		if f == nil {
			return Pipeline{}, fmt.Errorf("pipeline step %d: nil filter", i+1)
		}
	}
	return Pipeline{filters: slices.Clone(filters)}, nil
}

// Apply runs every step and returns the first error with its step index and type.
func (p Pipeline) Apply(ctx context.Context, src image.Image) (PipelineResult, error) {
	if _, err := bounds(ctx, src); err != nil {
		return PipelineResult{}, err
	}
	if len(p.filters) == 0 {
		r, err := skip(ctx, src, Diagnostics{})
		return PipelineResult{Image: r.Image}, err
	}
	steps := make([]Diagnostics, 0, len(p.filters))
	current := src
	var dst *image.NRGBA64
	for i, f := range p.filters {
		if err := ctx.Err(); err != nil {
			return PipelineResult{}, fmt.Errorf("pipeline step %d (%T): %w", i+1, f, err)
		}
		r, err := f.Apply(ctx, current)
		if err != nil {
			return PipelineResult{}, fmt.Errorf("pipeline step %d (%T): %w", i+1, f, err)
		}
		if r.Image == nil {
			return PipelineResult{}, fmt.Errorf("pipeline step %d (%T): nil result image", i+1, f)
		}
		if _, err := bounds(ctx, r.Image); err != nil {
			return PipelineResult{}, fmt.Errorf("pipeline step %d (%T): %w", i+1, f, err)
		}
		dst, current = r.Image, r.Image
		steps = append(steps, r.Diagnostics)
	}
	if err := ctx.Err(); err != nil {
		return PipelineResult{}, err
	}
	return PipelineResult{Image: dst, Steps: steps}, nil
}
