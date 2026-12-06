package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/uyo8os/aws-panel/internal/auth"
	ic "github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
)

const TrafficStopOperation = "lightsail.traffic_stop"

type lifecycleInput struct {
	contract.LifecycleRequest
	Protection *ic.TrafficProtection `json:"traffic_protection,omitempty"`
}

func (e *LifecycleExecutor) validProtection(action contract.LifecycleAction, rule *ic.TrafficProtection) bool {
	if !e.trafficStop {
		return rule == nil
	}
	if rule == nil || action != contract.StopInstance || rule.Percent < 1 || rule.Percent > 100 || rule.Schedule.Version < 1 {
		return false
	}
	_, scheduleErr := uuid.Parse(rule.Schedule.ID)
	_, stepErr := uuid.Parse(rule.SyncStepID)
	_, monthErr := time.Parse("2006-01", rule.Month)
	return scheduleErr == nil && stepErr == nil && monthErr == nil
}

func (e *LifecycleExecutor) checkProtection(ctx context.Context, actorID int64, binding oc.Binding, rule ic.TrafficProtection, arn string) error {
	if e.deps.CheckTrafficStop == nil {
		return oc.ErrUnavailable
	}
	err := e.deps.CheckTrafficStop(ctx, actorID, binding, rule, arn)
	if errors.Is(err, ic.ErrUnavailable) {
		return oc.ErrUnavailable
	}
	return err
}

func lifecycleBeforeWrite(spec lifecycleSpec, err error) oc.Result {
	if errors.Is(err, ic.ErrProtectionInactive) {
		return oc.Result{State: oc.Cancelled, Code: ic.ErrProtectionInactive.Code, ConfirmedAbsent: true, Output: spec.output("", ic.ErrProtectionInactive.Message)}
	}
	return noSend(err)
}

func (s *Service) EnqueueTrafficStop(ctx context.Context, actorID int64, binding oc.Binding, rule ic.TrafficProtection, arn, name string) (bool, error) {
	if !s.deps.WritesEnabled {
		return false, oc.ErrWritesDisabled
	}
	if err := s.actor(ctx, actorID); err != nil {
		return false, err
	}
	input := lifecycleInput{LifecycleRequest: contract.LifecycleRequest{ConnectionID: binding.ConnectionID, Region: binding.Region, Name: name, ARN: arn, Action: contract.StopInstance}, Protection: &rule}
	raw, _ := json.Marshal(input)
	sum := sha256.Sum256([]byte(rule.SyncStepID + "\x00" + arn))
	key := "traffic-stop-" + hex.EncodeToString(sum[:])
	if _, err := s.deps.Jobs.Submission(ctx, actorID, TrafficStopOperation, key, 1, raw); err == nil {
		return true, nil
	} else if !errors.Is(err, oc.ErrNotFound) {
		return false, err
	}
	plan, err := s.deps.Jobs.Prepare(ctx, actorID, oc.PlanRequest{
		Operation: TrafficStopOperation, InputVersion: 1, Input: raw, Targets: []oc.Target{{Binding: binding}},
	})
	if errors.Is(err, ic.ErrProtectionInactive) || errors.Is(err, contract.ErrInstanceNotFound) || errors.Is(err, contract.ErrInstanceState) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.deps.Jobs.Submit(ctx, actorID, oc.SubmitRequest{PlanID: plan.ID, IdempotencyKey: key}, auth.RequestMeta{RequestID: "traffic-protection-" + rule.Schedule.ID})
	if errors.Is(err, oc.ErrTargetBusy) {
		return false, nil
	}
	return err == nil, err
}
