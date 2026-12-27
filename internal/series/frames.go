package series

import (
	"bytes"
	"context"
	"fmt"
	"image/jpeg"
	"strconv"
)

// FrameRequest asks for one still: the episode it belongs to and an absolute
// media time.
type FrameRequest struct {
	ItemID string  `json:"itemId"`
	Path   string  `json:"path"`
	AtSec  float64 `json:"atSec"`
}

// Still is one rendered still.
type Still struct {
	ItemID string  `json:"itemId"`
	AtSec  float64 `json:"atSec"`
	JPEG   []byte  `json:"-"`
}

// FrameRenderer renders stills at nominated times. (S5)
type FrameRenderer interface {
	// Render returns one still per request, in request order.
	//  (framerenderer.render.1) Every returned frame is a JPEG FrameWidth pixels
	//  wide, produced by a local ffmpeg scale to FrameWidth; no file is written
	//  anywhere: the bytes come back in memory. (S5)
	//  (framerenderer.render.2) The result holds exactly one frame per request,
	//  in request order, each carrying its request's ItemID and AtSec. (S5)
	//  (framerenderer.render.3) More than MaxFramesPerRender requests are
	//  refused with an error and no frames. (S5)
	//  (framerenderer.render.4) A failure of any one frame returns an error and
	//  no frames: there are no partial results. (S5)
	//  (framerenderer.render.5) The command seeks to AtSec, so the still is the
	//  frame at the requested time and not the file's first frame. (R7)
	//  (framerenderer.render.6) Rendering is local and deterministic: no network
	//  or model call happens and equal requests return equal bytes. (R2, R7)
	Render(ctx context.Context, requests []FrameRequest) ([]Still, error)
}

// NewFrameRenderer returns a FrameRenderer that renders through runner and
// scales to params.FrameWidth, refusing more than params.MaxFramesPerRender
// requests.
//
//	(newframerenderer.1) A nil runner is an error. (S5)
func NewFrameRenderer(runner CommandRunner, params Params) (FrameRenderer, error) {
	if runner == nil {
		return nil, fmt.Errorf("series: NewFrameRenderer: runner is nil")
	}
	return &frameRenderer{runner: runner, params: params}, nil
}

// frameRenderer renders stills with the local ffmpeg through runner. It holds
// no state between calls, so one renderer serves concurrent renders. (R2)
type frameRenderer struct {
	runner CommandRunner
	params Params
}

// Render collects one still per request in request order. Nothing is returned
// until every still has rendered, so a failure anywhere leaves no partial
// result. (S5)
func (r *frameRenderer) Render(ctx context.Context, requests []FrameRequest) ([]Still, error) {
	if err := r.checkLimit(len(requests)); err != nil {
		return nil, err
	}
	stills := make([]Still, 0, len(requests))
	for _, request := range requests {
		still, err := r.renderOne(ctx, request)
		if err != nil {
			return nil, err
		}
		stills = append(stills, still)
	}
	return stills, nil
}

// checkLimit refuses a render larger than MaxFramesPerRender before any child
// starts, so the excess is never truncated into a shorter render.
//
//	(framerenderer.render.3)
func (r *frameRenderer) checkLimit(count int) error {
	if count > r.params.MaxFramesPerRender {
		return fmt.Errorf("series: render %d frames: %d over the limit of %d per render",
			count, count-r.params.MaxFramesPerRender, r.params.MaxFramesPerRender)
	}
	return nil
}

// renderOne renders one still in memory and proves it is a FrameWidth-wide
// JPEG; every error names the request that failed.
//
//	(framerenderer.render.1) (framerenderer.render.4) (framerenderer.render.5)
func (r *frameRenderer) renderOne(ctx context.Context, request FrameRequest) (Still, error) {
	if err := ctx.Err(); err != nil {
		return Still{}, frameError(request, err)
	}
	raw, err := r.runner.Output(ctx, "ffmpeg", r.renderArgs(request)...)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Still{}, frameError(request, ctxErr)
		}
		return Still{}, frameError(request, err)
	}
	if err := checkJPEG(raw, r.params.FrameWidth); err != nil {
		return Still{}, frameError(request, err)
	}
	return Still{ItemID: request.ItemID, AtSec: request.AtSec, JPEG: raw}, nil
}

// frameError names the request a failed render belongs to.
func frameError(request FrameRequest, err error) error {
	return fmt.Errorf("series: render frame of %q (%s) at %s s: %w",
		request.ItemID, request.Path, formatSeconds(request.AtSec), err)
}

// renderArgs builds the argv of one still: ffmpeg seeks to AtSec before the
// input, scales to FrameWidth and writes one JPEG to stdout, so the bytes come
// back in memory and no file is created.
//
//	(framerenderer.render.1) (framerenderer.render.5) (framerenderer.render.6)
func (r *frameRenderer) renderArgs(request FrameRequest) []string {
	return []string{
		"-nostdin",
		"-hide_banner",
		"-loglevel", "error",
		"-ss", formatSeconds(request.AtSec),
		"-i", request.Path,
		"-frames:v", "1",
		"-vf", "scale=" + strconv.Itoa(r.params.FrameWidth) + ":-1",
		"-f", "mjpeg",
		"-",
	}
}

// checkJPEG proves raw decodes as a JPEG exactly width pixels wide, so a child
// that answered with an error page, a truncated stream or an unscaled frame is
// refused instead of returned as a still.
//
//	(framerenderer.render.1)
func checkJPEG(raw []byte, width int) error {
	config, err := jpeg.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("not a JPEG: %w", err)
	}
	if width > 0 && config.Width != width {
		return fmt.Errorf("JPEG is %d px wide, want %d", config.Width, width)
	}
	return nil
}
