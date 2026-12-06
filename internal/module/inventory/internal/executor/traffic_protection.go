package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/uyo8os/aws-panel/internal/infra/clock"
	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/scope"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
)

const protectTrafficStep = "protect_traffic"

func (e *Executor) protectTraffic(ctx context.Context, call oc.Call) oc.Result {
	var rule contract.TrafficProtection
	if json.Unmarshal(call.Input, &rule) != nil {
		return failed(contract.ErrInvalid)
	}
	if !e.deps.CloudWritesEnabled {
		return protectionSkipped("云端写入已关闭，本次只同步流量")
	}
	if e.deps.EnqueueTrafficStop == nil {
		return failed(contract.ErrUnavailable)
	}
	for _, step := range call.Completed {
		if step.Kind == "fetch" {
			rule.SyncStepID = step.ID
			break
		}
	}
	if rule.SyncStepID == "" {
		return failed(contract.ErrInvalid)
	}
	now := clock.Now()
	rule.Month = now.UTC().Format("2006-01")
	binding := call.Target.Binding
	run, err := scope.ProtectionRun(ctx, e.deps.Store, call.ActorID, binding, rule, now)
	if errors.Is(err, contract.ErrProtectionInactive) {
		return protectionSkipped("防超额规则已变更或流量数据已更新")
	}
	if err != nil {
		return failed(err)
	}
	totals, err := e.deps.Store.TrafficProtectionTotals(ctx, run, binding.AccountID, binding.Region, rule.Month+"-01", "")
	if err != nil {
		return failed(err)
	}
	reached, submitted := 0, 0
	var submissionErr error
	for _, row := range totals {
		if !scope.ThresholdReached(row, rule.Percent) {
			continue
		}
		reached++
		if err := call.Check(ctx); err != nil {
			return failed(err)
		}
		queued, err := e.deps.EnqueueTrafficStop(ctx, call.ActorID, binding, rule, row.ARN, row.Name)
		if err != nil {
			if errors.Is(err, oc.ErrWritesDisabled) {
				return protectionSkipped("云端写入已关闭，已保存流量同步结果")
			}
			if _, retry := failureCode(err); submissionErr == nil || retry {
				submissionErr = err
			}
			continue
		}
		if queued {
			submitted++
		}
	}
	result := oc.Result{State: oc.Succeeded, Code: "TRAFFIC_PROTECTION_CHECKED"}
	if submissionErr != nil {
		result = failed(submissionErr)
	}
	result.Output.Summary = fmt.Sprintf("达到 %d%% 的实例 %d 台，已提交 %d 个防超额关机任务", rule.Percent, reached, submitted)
	return result
}

func protectionSkipped(summary string) oc.Result {
	return oc.Result{State: oc.Succeeded, Code: "TRAFFIC_PROTECTION_SKIPPED", Output: oc.Output{Summary: summary}}
}
