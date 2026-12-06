package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/google/uuid"
	"github.com/uyo8os/aws-panel/internal/auth"
	awsnet "github.com/uyo8os/aws-panel/internal/infra/aws"
	"github.com/uyo8os/aws-panel/internal/module/addresses"
	ic "github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/source"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/repository"
)

const LifecycleOperation = "lightsail.lifecycle"

var instanceName = regexp.MustCompile(`^\w[\w-]*\w$`)

type LifecycleExecutorDeps struct {
	Clients          Clients
	Cloud            source.LifecycleCloud
	Effects          repository.EffectStore
	CheckTrafficStop func(context.Context, int64, oc.Binding, ic.TrafficProtection, string) error
}

type LifecycleExecutor struct {
	deps        LifecycleExecutorDeps
	trafficStop bool
}

func NewLifecycleExecutor(deps LifecycleExecutorDeps) *LifecycleExecutor {
	return &LifecycleExecutor{deps: deps}
}

func NewTrafficStopExecutor(deps LifecycleExecutorDeps) *LifecycleExecutor {
	return &LifecycleExecutor{deps: deps, trafficStop: true}
}

func (e *LifecycleExecutor) Definition() oc.Definition {
	d := oc.Definition{ID: LifecycleOperation, Version: 1, InputVersion: 1, Title: "Lightsail 实例操作", WritesCloud: true, MaxAttempts: 60, Deadline: 20 * time.Minute, CallTimeout: 30 * time.Second}
	if e.trafficStop {
		d.ID, d.Title = TrafficStopOperation, "Lightsail 防超额关机"
	}
	return d
}

type lifecycleSpec struct {
	Target     contract.LifecycleRequest `json:"target"`
	State      string                    `json:"state"`
	CreatedAt  time.Time                 `json:"created_at"`
	Protection *ic.TrafficProtection     `json:"traffic_protection,omitempty"`
}

func normalizeLifecycle(req contract.LifecycleRequest) (contract.LifecycleRequest, error) {
	id, err := uuid.Parse(req.ConnectionID)
	if err != nil || req.Action.Label() == "" || len(req.Name) > 255 || !instanceName.MatchString(req.Name) || len(req.Region) > 30 || !regionPattern.MatchString(req.Region) || len(req.ARN) > 1024 {
		return req, contract.ErrLifecycleInput
	}
	resource, err := arn.Parse(req.ARN)
	if err != nil || resource.Partition != "aws" || resource.Service != "lightsail" || resource.Region != req.Region || resource.AccountID == "" || !strings.HasPrefix(resource.Resource, "Instance/") || resource.Resource == "Instance/" {
		return req, contract.ErrLifecycleInput
	}
	req.ConnectionID = id.String()
	return req, nil
}

func (e *LifecycleExecutor) Validate(raw json.RawMessage) (json.RawMessage, error) {
	var input lifecycleInput
	if json.Unmarshal(raw, &input) != nil || !e.validProtection(input.Action, input.Protection) {
		return nil, contract.ErrLifecycleInput
	}
	req, err := normalizeLifecycle(input.LifecycleRequest)
	if err != nil {
		return nil, err
	}
	input.LifecycleRequest = req
	return json.Marshal(input)
}

func matchesLifecycleBinding(req contract.LifecycleRequest, b oc.Binding) bool {
	resource, err := arn.Parse(req.ARN)
	return err == nil && req.ConnectionID == b.ConnectionID && req.Region == b.Region && resource.Partition == b.Partition && resource.AccountID == b.AWSAccountID
}

func (e *LifecycleExecutor) Plan(ctx context.Context, raw json.RawMessage, targets []oc.Target) ([]oc.ItemPlan, error) {
	var input lifecycleInput
	if len(targets) != 1 || json.Unmarshal(raw, &input) != nil || !e.validProtection(input.Action, input.Protection) || !matchesLifecycleBinding(input.LifecycleRequest, targets[0].Binding) {
		return nil, contract.ErrLifecycleInput
	}
	req := input.LifecycleRequest
	actor, ok := auth.Current(ctx)
	if !ok {
		return nil, oc.ErrForbidden
	}
	if input.Protection != nil {
		if err := e.checkProtection(ctx, actor.ID, targets[0].Binding, *input.Protection, req.ARN); err != nil {
			return nil, err
		}
	}
	cfg, err := e.deps.Clients.ConfigFor(ctx, actor.ID, req.ConnectionID, req.Region, false)
	if err != nil {
		return nil, publicError(err)
	}
	current, err := e.deps.Cloud.Instance(ctx, cfg, req.Name)
	if err != nil {
		return nil, publicError(err)
	}
	if current == nil {
		return nil, contract.ErrInstanceNotFound
	}
	if current.ARN != req.ARN || current.Name != req.Name || current.Region != req.Region || current.CreatedAt.IsZero() {
		return nil, contract.ErrInstanceChanged
	}
	if !req.Action.Allowed(current.State) {
		return nil, contract.ErrInstanceState
	}
	target := targets[0]
	target.LockKey = addresses.InstanceLocks("lightsail", req.Name, req.Name)[0]
	target.Key = target.LockKey
	target.Label = req.Name
	if len(target.Label) > 160 {
		target.Label = target.Label[:157] + "..."
	}
	spec := lifecycleSpec{Target: req, State: current.State, CreatedAt: current.CreatedAt, Protection: input.Protection}
	label := req.Action.Label()
	if input.Protection != nil {
		label = fmt.Sprintf("流量达到 %d%% 后关机", input.Protection.Percent)
	}
	step := oc.StepPlan{Kind: string(req.Action), Label: label, Input: json.RawMessage(encode(spec)), WritesCloud: true}
	return []oc.ItemPlan{{Target: target, Steps: []oc.StepPlan{step}}}, nil
}

func parseLifecycleCall(c oc.Call) (lifecycleSpec, error) {
	var spec lifecycleSpec
	if json.Unmarshal(c.Input, &spec) != nil {
		return spec, contract.ErrLifecycleInput
	}
	req, err := normalizeLifecycle(spec.Target)
	if err != nil || !matchesLifecycleBinding(req, c.Target.Binding) || string(req.Action) != c.Kind || spec.CreatedAt.IsZero() || !req.Action.Allowed(spec.State) {
		return spec, contract.ErrLifecycleInput
	}
	spec.Target = req
	return spec, nil
}

func (s lifecycleSpec) matches(v *source.Instance) bool {
	return v != nil && v.ARN == s.Target.ARN && v.Name == s.Target.Name && v.Region == s.Target.Region && v.CreatedAt.Equal(s.CreatedAt)
}

func (s lifecycleSpec) reached(v *source.Instance) bool {
	if v == nil {
		return s.Target.Action == contract.TerminateInstance
	}
	switch s.Target.Action {
	case contract.StartInstance:
		return v.State == "running"
	case contract.StopInstance:
		return v.State == "stopped"
	case contract.TerminateInstance:
		return v.State == "terminated"
	default:
		return false
	}
}

func (s lifecycleSpec) output(requestID, summary string) oc.Output {
	return oc.Output{ResourceID: s.Target.ARN, RequestID: requestID, Summary: summary}
}

func lifecycleLease(c oc.Call) oc.EffectLease {
	return oc.EffectLease{StepID: c.StepID, Epoch: c.LeaseEpoch, Owner: c.LeaseOwner}
}

func lifecycleEffect(c oc.Call) oc.Effect {
	hash := sha256.Sum256(c.Input)
	return oc.Effect{StepID: c.StepID, JobID: c.JobID, AccountID: c.Target.Binding.AccountID,
		Region: c.Target.Binding.Region, Purpose: "lightsail." + c.Kind, SpecHash: hex.EncodeToString(hash[:]), Token: c.Token}
}

type lifecycleReceipt struct {
	OperationID string `json:"operation_id,omitempty"`
}

func (s lifecycleSpec) matchingOperation(op source.Operation) bool {
	var operationType string
	switch s.Target.Action {
	case contract.StartInstance:
		operationType = "StartInstance"
	case contract.StopInstance:
		operationType = "StopInstance"
	case contract.RebootInstance:
		operationType = "RebootInstance"
	case contract.TerminateInstance:
		operationType = "DeleteInstance"
	}
	return op.ID != "" && len(op.ID) <= 256 && op.Name == s.Target.Name && op.Type == operationType && (op.Region == "" || op.Region == s.Target.Region)
}

func (s lifecycleSpec) receipt(ops []source.Operation) lifecycleReceipt {
	var result lifecycleReceipt
	for _, op := range ops {
		if s.matchingOperation(op) {
			if result.OperationID != "" && result.OperationID != op.ID {
				return lifecycleReceipt{}
			}
			result.OperationID = op.ID
		}
	}
	return result
}

func (e *LifecycleExecutor) Execute(ctx context.Context, c oc.Call) oc.Result {
	return e.run(ctx, c, false)
}

func (e *LifecycleExecutor) Reconcile(ctx context.Context, c oc.Call) oc.Result {
	return e.run(ctx, c, true)
}

func (e *LifecycleExecutor) run(ctx context.Context, c oc.Call, reconcile bool) oc.Result {
	spec, err := parseLifecycleCall(c)
	if err != nil || !e.validProtection(spec.Target.Action, spec.Protection) {
		return oc.Result{State: oc.Attention, Code: "INVALID_STORED_INPUT"}
	}
	row, err := e.deps.Effects.Effect(ctx, c.StepID)
	if err != nil {
		return observeFailure(err)
	}
	if row != nil {
		want := lifecycleEffect(c)
		if row.JobID != want.JobID || row.AccountID != want.AccountID || row.Region != want.Region || row.Purpose != want.Purpose || row.Token != want.Token || row.SpecHash != want.SpecHash {
			return oc.Result{State: oc.Attention, Code: "EFFECT_MISMATCH", Output: spec.output("", "请求记录与目标不一致，请核对任务")}
		}
		if row.State == "confirmed" {
			return lifecycleSuccess(spec, row.RequestID)
		}
		if row.State == "dispatched" {
			return e.reconcile(ctx, c, spec, *row)
		}
	}
	if reconcile {
		return oc.Result{State: oc.Retry, Code: "LIGHTSAIL_NOT_DISPATCHED", After: time.Second, ConfirmedAbsent: true}
	}
	return e.dispatch(ctx, c, spec)
}

func (e *LifecycleExecutor) dispatch(ctx context.Context, c oc.Call, spec lifecycleSpec) oc.Result {
	if spec.Protection != nil && c.Check != nil {
		check := c.Check
		c.Check = func(ctx context.Context) error {
			if err := check(ctx); err != nil {
				return err
			}
			return e.checkProtection(ctx, c.ActorID, c.Target.Binding, *spec.Protection, spec.Target.ARN)
		}
	}
	cfg, err := configForCall(ctx, e.deps.Clients, c, true)
	if err != nil {
		return lifecycleBeforeWrite(spec, err)
	}
	instance, err := e.deps.Cloud.Instance(ctx, cfg, spec.Target.Name)
	if err != nil {
		return lifecycleBeforeWrite(spec, err)
	}
	if instance != nil && !spec.matches(instance) {
		return noSend(contract.ErrInstanceChanged)
	}
	if spec.reached(instance) {
		return lifecycleSuccess(spec, "")
	}
	if instance == nil {
		return noSend(contract.ErrInstanceNotFound)
	}
	if instance.State != spec.State {
		return noSend(contract.ErrInstanceState)
	}
	row, err := e.deps.Effects.PrepareEffect(ctx, lifecycleEffect(c), lifecycleLease(c))
	if err != nil {
		return noSend(err)
	}
	if row.State != "prepared" && row.State != "rejected" {
		return lifecycleWaiting(spec, row.RequestID)
	}
	if spec.Protection != nil {
		if err := c.Check(ctx); err != nil {
			return lifecycleBeforeWrite(spec, err)
		}
	}
	row, err = e.deps.Effects.DispatchEffect(ctx, c.StepID, lifecycleLease(c))
	if err != nil {
		return observeFailure(err)
	}
	result, err := e.deps.Cloud.Manage(ctx, cfg, spec.Target.Action, spec.Target.Name)
	if err != nil {
		if errors.Is(err, ic.ErrProtectionInactive) {
			row.State, row.Code = "rejected", ic.ErrProtectionInactive.Code
			if err := e.deps.Effects.RecordEffect(ctx, row, lifecycleLease(c)); err != nil {
				return observeFailure(err)
			}
			return lifecycleBeforeWrite(spec, err)
		}
		failure := awsnet.ClassifyError(err)
		row.RequestID = failure.RequestID
		switch failure.Code {
		case "AWS_ACCESS_DENIED", "AWS_INVALID_REQUEST", "AWS_STATE_CONFLICT", "AWS_QUOTA_EXCEEDED", "AWS_REGION_UNAVAILABLE":
			return e.reject(ctx, c, spec, row, failure.Code)
		}
		if row.RequestID != "" {
			row.ResourceID = spec.Target.ARN
			row.Code = "LIGHTSAIL_RESULT_UNCONFIRMED"
			if err := e.deps.Effects.RecordEffect(ctx, row, lifecycleLease(c)); err != nil {
				return observeFailure(err)
			}
		}
		return lifecycleWaiting(spec, row.RequestID)
	}
	row.ResourceID = spec.Target.ARN
	row.RequestID = result.RequestID
	row.Code = "LIGHTSAIL_REQUEST_ACCEPTED"
	row.Proof = encode(spec.receipt(result.Operations))
	if err := e.deps.Effects.RecordEffect(ctx, row, lifecycleLease(c)); err != nil {
		return observeFailure(err)
	}
	return lifecycleWaiting(spec, row.RequestID)
}

func (e *LifecycleExecutor) reconcile(ctx context.Context, c oc.Call, spec lifecycleSpec, row oc.Effect) oc.Result {
	cfg, err := configForCall(ctx, e.deps.Clients, c, false)
	if err != nil {
		return observeFailure(err)
	}
	instance, err := e.deps.Cloud.Instance(ctx, cfg, spec.Target.Name)
	if err != nil {
		return observeFailure(err)
	}
	if (instance != nil && !spec.matches(instance)) || (instance == nil && spec.Target.Action != contract.TerminateInstance) {
		return oc.Result{State: oc.Attention, Code: "LIGHTSAIL_INSTANCE_CHANGED", Output: spec.output(row.RequestID, "实例已变更，请核对 AWS 中的资源与操作记录")}
	}
	if spec.reached(instance) {
		return e.confirm(ctx, c, spec, row)
	}
	var receipt lifecycleReceipt
	if json.Unmarshal([]byte(row.Proof), &receipt) != nil {
		return oc.Result{State: oc.Attention, Code: "EFFECT_MISMATCH", Output: spec.output(row.RequestID, "无法核对已保存的 AWS 请求记录")}
	}
	if receipt.OperationID == "" {
		if spec.Target.Action == contract.RebootInstance {
			return oc.Result{State: oc.Attention, Code: "LIGHTSAIL_REBOOT_UNCONFIRMED", Output: spec.output(row.RequestID, "重启结果待人工核对，请查看 Lightsail 操作记录")}
		}
		return lifecycleWaiting(spec, row.RequestID)
	}
	op, err := e.deps.Cloud.Operation(ctx, cfg, receipt.OperationID)
	if err != nil {
		return observeFailure(err)
	}
	if op == nil {
		return lifecycleWaiting(spec, row.RequestID)
	}
	if op.ID != receipt.OperationID || !spec.matchingOperation(*op) {
		return oc.Result{State: oc.Attention, Code: "EFFECT_MISMATCH", Output: spec.output(row.RequestID, "AWS 操作记录与实例或动作不一致")}
	}
	if op.Terminal && (op.State == "Failed" || op.Code != "") {
		return e.reject(ctx, c, spec, row, "LIGHTSAIL_OPERATION_FAILED")
	}
	if spec.Target.Action == contract.RebootInstance && op.Terminal && (op.State == "Completed" || op.State == "Succeeded") && instance.State == "running" {
		return e.confirm(ctx, c, spec, row)
	}
	return lifecycleWaiting(spec, row.RequestID)
}

func (e *LifecycleExecutor) confirm(ctx context.Context, c oc.Call, spec lifecycleSpec, row oc.Effect) oc.Result {
	row.ResourceID = spec.Target.ARN
	row.State = "confirmed"
	row.Code = "LIGHTSAIL_STATE_CONFIRMED"
	if err := e.deps.Effects.RecordEffect(ctx, row, lifecycleLease(c)); err != nil {
		return observeFailure(err)
	}
	return lifecycleSuccess(spec, row.RequestID)
}

func (e *LifecycleExecutor) reject(ctx context.Context, c oc.Call, spec lifecycleSpec, row oc.Effect, code string) oc.Result {
	row.State = "rejected"
	row.Code = code
	if err := e.deps.Effects.RecordEffect(ctx, row, lifecycleLease(c)); err != nil {
		return observeFailure(err)
	}
	return oc.Result{State: oc.Failed, Code: code, ConfirmedAbsent: true, Output: spec.output(row.RequestID, "AWS 操作失败，请核对实例状态、连接和 IAM 权限")}
}

func lifecycleWaiting(spec lifecycleSpec, requestID string) oc.Result {
	return oc.Result{State: oc.Waiting, Code: "LIGHTSAIL_STATE_PENDING", After: 10 * time.Second, Output: spec.output(requestID, "正在查询 AWS 操作结果")}
}

func lifecycleSuccess(spec lifecycleSpec, requestID string) oc.Result {
	summary := "已确认实例达到目标状态，可同步资源更新列表"
	if spec.Target.Action == contract.RebootInstance {
		summary = "AWS 已确认重启完成，可检查实例内服务的运行状态"
	}
	return oc.Result{State: oc.Succeeded, Code: "LIGHTSAIL_STATE_CONFIRMED", Output: spec.output(requestID, summary)}
}
