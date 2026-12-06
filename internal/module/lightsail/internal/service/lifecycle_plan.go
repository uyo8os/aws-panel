package service

import (
	"context"
	"encoding/json"

	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
)

func (s *Service) PrepareLifecycle(ctx context.Context, actorID int64, req contract.LifecycleRequest) (contract.LifecyclePreview, error) {
	if err := s.actor(ctx, actorID); err != nil {
		return contract.LifecyclePreview{}, err
	}
	req, err := normalizeLifecycle(req)
	if err != nil {
		return contract.LifecyclePreview{}, err
	}
	plan, err := s.deps.Jobs.Prepare(ctx, actorID, oc.PlanRequest{
		Operation: LifecycleOperation, InputVersion: 1, Input: json.RawMessage(encode(req)),
		Targets: []oc.Target{{Binding: oc.Binding{ConnectionID: req.ConnectionID, Region: req.Region}}},
	})
	if err != nil {
		return contract.LifecyclePreview{}, publicError(err)
	}
	return lifecyclePreview(plan)
}

func (s *Service) LifecyclePlan(ctx context.Context, actorID int64, id string) (contract.LifecyclePreview, error) {
	if err := s.actor(ctx, actorID); err != nil {
		return contract.LifecyclePreview{}, err
	}
	plan, err := s.deps.Jobs.Plan(ctx, actorID, id)
	if err != nil {
		return contract.LifecyclePreview{}, publicError(err)
	}
	return lifecyclePreview(plan)
}

func (s *Service) SubmitLifecycle(ctx context.Context, actorID int64, id, key string, meta auth.RequestMeta) (oc.Job, error) {
	if _, err := s.LifecyclePlan(ctx, actorID, id); err != nil {
		return oc.Job{}, err
	}
	job, err := s.deps.Jobs.Submit(ctx, actorID, oc.SubmitRequest{PlanID: id, IdempotencyKey: key}, meta)
	return job, publicError(err)
}

func lifecyclePreview(plan oc.Plan) (contract.LifecyclePreview, error) {
	if plan.Operation != LifecycleOperation {
		return contract.LifecyclePreview{}, publicError(oc.ErrNotFound)
	}
	var spec lifecycleSpec
	if len(plan.Items) != 1 || len(plan.Items[0].Steps) != 1 || json.Unmarshal(plan.Items[0].Steps[0].Input, &spec) != nil {
		return contract.LifecyclePreview{}, publicError(oc.ErrUnavailable)
	}
	return contract.LifecyclePreview{ID: plan.ID, Target: spec.Target, AWSAccountID: plan.Items[0].Target.Binding.AWSAccountID, State: spec.State, ExpiresAt: plan.ExpiresAt, CanSubmit: plan.CanSubmit}, nil
}
