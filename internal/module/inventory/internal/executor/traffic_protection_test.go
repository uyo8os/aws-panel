package executor

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/inventory/entity"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/scope"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/repository"
)

const protectionConnection = "2cb78d2e-13ef-4a3a-8165-08825560c60a"
const protectionRegion = "ap-northeast-1"
const protectionSchedule = "c3d2cf44-3990-49fe-93f6-e579a805e495"

type protectionStore struct {
	repository.InventoryStore
	schedule entity.Schedule
	run      entity.Run
	totals   []entity.TrafficProtectionTotal
}

func (s *protectionStore) Schedule(context.Context, string) (entity.Schedule, error) {
	return s.schedule, nil
}

func (s *protectionStore) CompletedRun(context.Context, string, string) (*entity.Run, error) {
	return &s.run, nil
}

func (s *protectionStore) TrafficProtectionTotals(context.Context, entity.Run, string, string, string, string) ([]entity.TrafficProtectionTotal, error) {
	return s.totals, nil
}

func TestTrafficProtectionNeedsScheduledLightsailTraffic(t *testing.T) {
	target := contract.RefreshTarget{ConnectionID: protectionConnection, Kind: contract.LightsailTraffic, Region: protectionRegion, StopAtPercent: 90}
	input := contract.RefreshInput{Targets: []contract.RefreshTarget{target}}
	executor := New(Deps{})
	raw, _ := json.Marshal(input)
	if _, err := executor.Validate(raw); err == nil {
		t.Fatal("a manual sync should not accept an automatic stop threshold")
	}
	input.Schedule = &contract.ScheduleRef{ID: protectionSchedule, Version: 1}
	input.Targets[0].Kind = contract.EC2Traffic
	raw, _ = json.Marshal(input)
	if _, err := executor.Validate(raw); err == nil {
		t.Fatal("an EC2 traffic scope should not accept Lightsail automatic stop")
	}
	input.Targets[0] = target
	input.Targets[0].StopAtPercent = 101
	raw, _ = json.Marshal(input)
	if _, err := executor.Validate(raw); err == nil {
		t.Fatal("a threshold above 100 must be rejected")
	}
	input.Targets[0] = target
	raw, _ = json.Marshal(input)
	valid, err := executor.Validate(raw)
	if err != nil {
		t.Fatal(err)
	}
	items, err := executor.Plan(t.Context(), valid, []oc.Target{{Key: scope.InputKey(target), Binding: oc.Binding{AccountID: "account", ConnectionID: protectionConnection, Region: protectionRegion, Partition: "aws"}}})
	if err != nil || len(items) != 1 || len(items[0].Steps) != 2 || items[0].Steps[0].Kind != "fetch" || items[0].Steps[1].Kind != protectTrafficStep || items[0].Steps[1].WritesCloud {
		t.Fatalf("automatic stop selection must follow the successful read step: %+v, %v", items, err)
	}
}

func TestTrafficProtectionChecksEachInstanceAndRequiresActiveRule(t *testing.T) {
	now := time.Now().UTC()
	ref := contract.ScheduleRef{ID: protectionSchedule, Version: 2}
	input, _ := json.Marshal(contract.TrafficProtection{Schedule: ref, Percent: 90})
	request, _ := json.Marshal(contract.RefreshInput{Targets: []contract.RefreshTarget{{ConnectionID: protectionConnection, Kind: contract.LightsailTraffic, Region: protectionRegion, StopAtPercent: 90}}})
	store := &protectionStore{
		schedule: entity.Schedule{ID: ref.ID, ActorID: 7, Active: true, Version: ref.Version, Request: string(request)},
		run:      entity.Run{ConnectionID: protectionConnection, StartedAt: now, FinishedAt: &now},
		totals: []entity.TrafficProtectionTotal{
			{ARN: "below", BytesIn: 450, BytesOut: 449, AllowanceBytes: 1000},
			{ARN: "at", BytesIn: 450, BytesOut: 450, AllowanceBytes: 1000},
			{ARN: "larger-plan", BytesIn: 450, BytesOut: 450, AllowanceBytes: 2000},
			{ARN: "unknown-allowance", BytesOut: 1000},
		},
	}
	var queued []string
	executor := New(Deps{Store: store, CloudWritesEnabled: true, EnqueueTrafficStop: func(_ context.Context, actor int64, binding oc.Binding, rule contract.TrafficProtection, arn, _ string) (bool, error) {
		if actor != 7 || binding.Region != protectionRegion || rule.Month != now.Format("2006-01") || rule.SyncStepID != "fetch-step" {
			t.Fatalf("automatic stop lost its scope or source: %d, %+v, %+v", actor, binding, rule)
		}
		queued = append(queued, arn)
		return true, nil
	}})
	call := oc.Call{Kind: protectTrafficStep, Input: input, ActorID: 7, Check: func(context.Context) error { return nil },
		Completed: []oc.StepOutput{{ID: "fetch-step", Kind: "fetch"}}, Target: oc.Target{Binding: oc.Binding{AccountID: "account", ConnectionID: protectionConnection, Region: protectionRegion, Partition: "aws"}}}
	if result := executor.Execute(t.Context(), call); result.State != oc.Succeeded || len(queued) != 1 || queued[0] != "at" || !strings.Contains(result.Output.Summary, "达到 90% 的实例 1 台") {
		t.Fatalf("unexpected protected instances or result: %v, %+v", queued, result)
	}
	queued = nil
	store.run.StartedAt = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Add(-time.Second)
	if result := executor.Execute(t.Context(), call); result.Code != "TRAFFIC_PROTECTION_SKIPPED" || len(queued) != 0 {
		t.Fatalf("previous-month observations should not cause a stop: %+v, %v", result, queued)
	}
	store.run.StartedAt = now
	store.schedule.Version++
	if result := executor.Execute(t.Context(), call); result.Code != "TRAFFIC_PROTECTION_SKIPPED" || len(queued) != 0 {
		t.Fatalf("changed rules should not cause a stop: %+v, %v", result, queued)
	}
	store.schedule.Version = ref.Version
	executor.deps.CloudWritesEnabled = false
	if result := executor.Execute(t.Context(), call); result.Code != "TRAFFIC_PROTECTION_SKIPPED" || len(queued) != 0 {
		t.Fatalf("read-only mode should not cause a stop: %+v, %v", result, queued)
	}
}

func TestThresholdComparisonRoundsUpAndAvoidsOverflow(t *testing.T) {
	row := entity.TrafficProtectionTotal{BytesIn: 9, AllowanceBytes: 11}
	if scope.ThresholdReached(row, 90) {
		t.Fatal("9 bytes is below 90% of 11 bytes")
	}
	row.BytesOut = 1
	if !scope.ThresholdReached(row, 90) {
		t.Fatal("10 bytes reaches 90% of 11 bytes")
	}
	row = entity.TrafficProtectionTotal{BytesIn: math.MaxInt64, BytesOut: math.MaxInt64, AllowanceBytes: math.MaxInt64}
	if !scope.ThresholdReached(row, 100) {
		t.Fatal("byte sums and limits must not overflow")
	}
}
