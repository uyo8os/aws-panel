package http

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	"github.com/uyo8os/aws-panel/internal/transport/http/view"
	"github.com/uyo8os/aws-panel/pkg/httpx"
)

const lifecyclePlansPath = "/lightsail/instance-plans"

type LifecyclePreviewResponse struct {
	Data      contract.LifecyclePreview `json:"data"`
	RequestID string                    `json:"request_id"`
}

type lifecycleView struct {
	Preview contract.LifecyclePreview
	CSRF    string
}

func (h *Handler) renderLifecycle(ctx context.Context, c *app.RequestContext, code int, name string, model any) {
	body, err := h.renderer.Page(name, view.Layout(ctx, "Lightsail 实例操作", "lightsail"), model)
	view.HTML(c, code, body, err)
}

func (h *Handler) failLifecycle(ctx context.Context, c *app.RequestContext, err error) {
	code, fault := status(err)
	if api(c) {
		httpx.Failure(c, code, fault.Code, fault.Message)
		return
	}
	h.renderLifecycle(ctx, c, code, "inventory-error", fault.Message)
}

// PrepareLifecycle previews one Lightsail instance operation using live state.
// @Summary Preview a Lightsail instance operation
// @Tags lightsail
// @Accept json
// @Produce json
// @Security SessionCookie && CSRFToken
// @Param request body contract.LifecycleRequest true "Instance identity and action"
// @Success 201 {object} LifecyclePreviewResponse
// @Failure 400,401,403,404,409,503 {object} httpx.Envelope
// @Router /lightsail/instance-plans [post]
func (h *Handler) PrepareLifecycle(ctx context.Context, c *app.RequestContext) {
	var req contract.LifecycleRequest
	if api(c) {
		if err := decode(c, &req); err != nil {
			h.failLifecycle(ctx, c, contract.ErrLifecycleInput)
			return
		}
	} else {
		req = contract.LifecycleRequest{ConnectionID: c.Query("connection_id"), Region: c.Query("region"), Name: c.Query("instance_name"), ARN: c.Query("instance_arn"), Action: contract.LifecycleAction(c.Query("action"))}
	}
	result, err := h.service.PrepareLifecycle(ctx, actor(ctx), req)
	if err != nil {
		h.failLifecycle(ctx, c, err)
		return
	}
	if api(c) {
		httpx.Success(c, 201, result)
		return
	}
	view.Redirect(c, lifecyclePlansPath+"/"+result.ID)
}

// LifecyclePlan returns the saved preview of one Lightsail instance operation.
// @Summary Get Lightsail instance operation preview
// @Tags lightsail
// @Produce json
// @Security SessionCookie
// @Param id path string true "Plan UUID"
// @Success 200 {object} LifecyclePreviewResponse
// @Failure 400,401,403,404,503 {object} httpx.Envelope
// @Router /lightsail/instance-plans/{id} [get]
func (h *Handler) LifecyclePlan(ctx context.Context, c *app.RequestContext) {
	result, err := h.service.LifecyclePlan(ctx, actor(ctx), c.Param("id"))
	if err != nil {
		h.failLifecycle(ctx, c, err)
		return
	}
	if api(c) {
		httpx.Success(c, 200, result)
		return
	}
	h.renderLifecycle(ctx, c, 200, "lightsail-lifecycle", lifecycleView{Preview: result, CSRF: auth.CSRF(ctx)})
}

// SubmitLifecycle confirms the preview and enqueues the durable instance task.
// @Summary Submit a Lightsail instance operation
// @Tags lightsail
// @Accept json
// @Produce json
// @Security SessionCookie && CSRFToken
// @Param id path string true "Plan UUID"
// @Param request body SubmitRequest true "Idempotency key"
// @Success 202 {object} JobResponse
// @Failure 400,401,403,404,409,503 {object} httpx.Envelope
// @Router /lightsail/instance-plans/{id}/submit [post]
func (h *Handler) SubmitLifecycle(ctx context.Context, c *app.RequestContext) {
	var req SubmitRequest
	if api(c) {
		if err := decode(c, &req); err != nil {
			h.failLifecycle(ctx, c, contract.ErrLifecycleInput)
			return
		}
	} else {
		// A refreshed preview or a double-click keeps the same submission key.
		req.IdempotencyKey = c.Param("id")
	}
	job, err := h.service.SubmitLifecycle(ctx, actor(ctx), c.Param("id"), req.IdempotencyKey, auth.Meta(ctx))
	if err != nil {
		if string(c.GetHeader("HX-Request")) == "true" && !api(c) {
			code, fault := status(err)
			body, renderErr := h.renderer.Render("job-action-error", fault.Message)
			view.HTML(c, code, body, renderErr)
			return
		}
		h.failLifecycle(ctx, c, err)
		return
	}
	if api(c) {
		c.Header("Location", "/api/v1/jobs/"+job.ID)
		httpx.Success(c, 202, job)
		return
	}
	view.Redirect(c, "/jobs/"+job.ID)
}
