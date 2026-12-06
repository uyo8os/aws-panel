package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/uyo8os/aws-panel/internal/auth"
	ic "github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/source"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
)

type lifecycleClients struct{}

func (lifecycleClients) ConfigFor(_ context.Context, _ int64, _, region string, _ bool) (aws.Config, error) {
	return aws.Config{Region: region}, nil
}

func (lifecycleClients) ConfigForBound(ctx context.Context, _ int64, _, region string, _ bool, _ string, guard func(context.Context) error) (aws.Config, error) {
	return aws.Config{Region: region}, guard(ctx)
}

type lifecycleCloudStub struct {
	instance  *source.Instance
	operation source.Operation
	sendError error
	requests  []contract.LifecycleAction
}

func (s *lifecycleCloudStub) Instance(context.Context, aws.Config, string) (*source.Instance, error) {
	return s.instance, nil
}

func (s *lifecycleCloudStub) Manage(_ context.Context, _ aws.Config, action contract.LifecycleAction, _ string) (source.OperationReceipt, error) {
	s.requests = append(s.requests, action)
	if s.sendError != nil {
		return source.OperationReceipt{}, s.sendError
	}
	return source.OperationReceipt{Operations: []source.Operation{s.operation}, RequestID: "request-id"}, nil
}

func (s *lifecycleCloudStub) Operation(_ context.Context, _ aws.Config, id string) (*source.Operation, error) {
	if id != s.operation.ID {
		return nil, errors.New("wrong operation receipt")
	}
	return &s.operation, nil
}

type lifecycleEffectsStub struct{ row *oc.Effect }

func (s *lifecycleEffectsStub) Effect(context.Context, string) (*oc.Effect, error) {
	return s.row, nil
}

func (s *lifecycleEffectsStub) PrepareEffect(_ context.Context, row oc.Effect, _ oc.EffectLease) (oc.Effect, error) {
	if s.row == nil {
		row.State, row.Proof = "prepared", "{}"
		s.row = &row
	}
	return *s.row, nil
}

func (s *lifecycleEffectsStub) DispatchEffect(context.Context, string, oc.EffectLease) (oc.Effect, error) {
	if s.row.State != "prepared" && s.row.State != "rejected" {
		return oc.Effect{}, oc.ErrEffect
	}
	s.row.State = "dispatched"
	s.row.SendCount++
	return *s.row, nil
}

func (s *lifecycleEffectsStub) RecordEffect(_ context.Context, row oc.Effect, _ oc.EffectLease) error {
	s.row = &row
	return nil
}

func lifecycleTestPlan(t *testing.T, action contract.LifecycleAction, state, operationType string) (*LifecycleExecutor, *lifecycleCloudStub, oc.Call) {
	t.Helper()
	const connection = "00000000-0000-0000-0000-000000000001"
	const region, account = "ap-northeast-1", "123456789012"
	instance := &source.Instance{ARN: "arn:aws:lightsail:" + region + ":" + account + ":Instance/instance-one", Name: "Debian-1", Region: region, State: state, CreatedAt: time.Now().UTC()}
	cloud := &lifecycleCloudStub{instance: instance, operation: source.Operation{ID: "op-id", Name: instance.Name, Type: operationType, Region: region, State: "Started"}}
	executor := NewLifecycleExecutor(LifecycleExecutorDeps{Clients: lifecycleClients{}, Cloud: cloud, Effects: &lifecycleEffectsStub{}})
	req := contract.LifecycleRequest{ConnectionID: connection, Region: region, Name: instance.Name, ARN: instance.ARN, Action: action}
	raw, err := executor.Validate(json.RawMessage(encode(req)))
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{ID: 1, Role: "admin"}, "")
	target := oc.Target{Binding: oc.Binding{AccountID: "account-id", AWSAccountID: account, Partition: "aws", ConnectionID: connection, Region: region}}
	items, err := executor.Plan(ctx, raw, []oc.Target{target})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(items[0].Steps) != 1 || !items[0].Steps[0].WritesCloud || items[0].Target.LockKey == "" {
		t.Fatal("plan must pin a single cloud-write step and lock its target")
	}
	step := items[0].Steps[0]
	call := oc.Call{JobID: "job", StepID: "step", Token: "token", Target: items[0].Target, Kind: step.Kind, Input: step.Input, Check: func(context.Context) error { return nil }}
	return executor, cloud, call
}

func TestLifecycleExecuteAndReconcile(t *testing.T) {
	for _, tc := range []struct {
		action                       contract.LifecycleAction
		before, after, operationType string
	}{
		{contract.StartInstance, "stopped", "running", "StartInstance"},
		{contract.StopInstance, "running", "stopped", "StopInstance"},
		{contract.RebootInstance, "running", "running", "RebootInstance"},
		{contract.TerminateInstance, "stopped", "", "DeleteInstance"},
	} {
		t.Run(string(tc.action), func(t *testing.T) {
			executor, cloud, call := lifecycleTestPlan(t, tc.action, tc.before, tc.operationType)
			if got := executor.Execute(t.Context(), call); got.State != oc.Waiting || len(cloud.requests) != 1 || cloud.requests[0] != tc.action {
				t.Fatalf("unexpected write result: %+v, sends: %v", got, cloud.requests)
			}
			if got := executor.Reconcile(t.Context(), call); got.State != oc.Waiting {
				t.Fatalf("reported success before AWS finished: %+v", got)
			}
			if tc.after == "" {
				cloud.instance = nil
			} else {
				cloud.instance.State = tc.after
			}
			cloud.operation.State = "Succeeded"
			if tc.action == contract.RebootInstance {
				if got := executor.Reconcile(t.Context(), call); got.State != oc.Waiting {
					t.Fatalf("reboot operation is still in progress: %+v", got)
				}
			}
			cloud.operation.Terminal = true
			if got := executor.Reconcile(t.Context(), call); got.State != oc.Succeeded || got.Output.RequestID != "request-id" {
				t.Fatalf("could not confirm the operation: %+v", got)
			}
			if got := executor.Execute(t.Context(), call); got.State != oc.Succeeded || len(cloud.requests) != 1 {
				t.Fatalf("replayed completed write: %+v, sends: %v", got, cloud.requests)
			}
		})
	}
}

func TestLifecycleReplacedInstanceAndUncertainReboot(t *testing.T) {
	t.Run("cloud writes disabled", func(t *testing.T) {
		executor, cloud, call := lifecycleTestPlan(t, contract.StopInstance, "running", "StopInstance")
		call.Check = func(context.Context) error { return oc.ErrWritesDisabled }
		if got := executor.Execute(t.Context(), call); got.Code != oc.ErrWritesDisabled.Code || len(cloud.requests) != 0 {
			t.Fatalf("disabled cloud writes were not blocked: %+v, sends: %v", got, cloud.requests)
		}
	})

	t.Run("same name different ARN", func(t *testing.T) {
		executor, cloud, call := lifecycleTestPlan(t, contract.TerminateInstance, "running", "DeleteInstance")
		cloud.instance.ARN += "-replacement"
		if got := executor.Execute(t.Context(), call); got.State != oc.Failed || got.Code != "CONFLICT" || len(cloud.requests) != 0 {
			t.Fatalf("replacement instance could be modified: %+v, sends: %v", got, cloud.requests)
		}
	})
	t.Run("uncertain reboot", func(t *testing.T) {
		executor, cloud, call := lifecycleTestPlan(t, contract.RebootInstance, "running", "RebootInstance")
		cloud.sendError = context.DeadlineExceeded
		if got := executor.Execute(t.Context(), call); got.State != oc.Waiting {
			t.Fatalf("ambiguous write must enter reconciliation: %+v", got)
		}
		if got := executor.Reconcile(t.Context(), call); got.State != oc.Attention || got.Code != "LIGHTSAIL_REBOOT_UNCONFIRMED" {
			t.Fatalf("running status must not prove a reboot: %+v", got)
		}
		if got := executor.Execute(t.Context(), call); got.State != oc.Attention || len(cloud.requests) != 1 {
			t.Fatalf("ambiguous reboot was repeated: %+v, sends: %v", got, cloud.requests)
		}
	})
}

func TestAutomaticStopRechecksTheRuleWithoutBlockingReconciliation(t *testing.T) {
	manual, cloud, call := lifecycleTestPlan(t, contract.StopInstance, "running", "StopInstance")
	var spec lifecycleSpec
	if err := json.Unmarshal(call.Input, &spec); err != nil {
		t.Fatal(err)
	}
	rule := ic.TrafficProtection{
		Schedule:   ic.ScheduleRef{ID: "c3d2cf44-3990-49fe-93f6-e579a805e495", Version: 2},
		SyncStepID: "a1ad76d2-fb46-41ad-9738-403634bde8a3", Month: time.Now().UTC().Format("2006-01"), Percent: 90,
	}
	raw, _ := json.Marshal(lifecycleInput{LifecycleRequest: spec.Target, Protection: &rule})
	if _, err := manual.Validate(raw); err == nil {
		t.Fatal("manual lifecycle entry point accepted an automatic rule")
	}
	active := true
	checks := 0
	deps := manual.deps
	deps.CheckTrafficStop = func(_ context.Context, actor int64, _ oc.Binding, got ic.TrafficProtection, arn string) error {
		if actor != 1 || got != rule || arn != spec.Target.ARN {
			t.Fatalf("wrong automatic stop authorization: %d, %+v, %s", actor, got, arn)
		}
		checks++
		if !active {
			return ic.ErrProtectionInactive
		}
		return nil
	}
	executor := NewTrafficStopExecutor(deps)
	valid, err := executor.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{ID: 1, Role: "admin"}, "")
	items, err := executor.Plan(ctx, valid, []oc.Target{call.Target})
	if err != nil {
		t.Fatal(err)
	}
	call.ActorID = 1
	call.Input = items[0].Steps[0].Input
	active = false
	if result := executor.Execute(ctx, call); result.Code != ic.ErrProtectionInactive.Code || result.State != oc.Cancelled || len(cloud.requests) != 0 {
		t.Fatalf("inactive protection must suppress the AWS request: %+v, %v", result, cloud.requests)
	}
	active = true
	if result := executor.Execute(ctx, call); result.State != oc.Waiting || len(cloud.requests) != 1 || cloud.requests[0] != contract.StopInstance {
		t.Fatalf("active rule should issue one stop: %+v, %v", result, cloud.requests)
	}
	active = false
	checksBeforeReconcile := checks
	cloud.instance.State = "stopped"
	if result := executor.Reconcile(ctx, call); result.State != oc.Succeeded || checks != checksBeforeReconcile || len(cloud.requests) != 1 {
		t.Fatalf("accepted stop must reconcile without issuing a new write: %+v, %v", result, cloud.requests)
	}
}
