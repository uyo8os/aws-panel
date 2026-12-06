package scope

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/inventory/entity"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/repository"
)

func CheckSchedule(targets []contract.RefreshTarget, schedule *contract.ScheduleRef) error {
	protected := false
	for _, target := range targets {
		if target.StopAtPercent > 0 {
			protected = true
			break
		}
	}
	if schedule == nil {
		if protected {
			return &contract.Error{Code: contract.ErrInvalid.Code, Message: "防超额关机只可在定时同步中开启"}
		}
		return nil
	}
	if _, err := uuid.Parse(schedule.ID); err != nil || schedule.Version < 1 || !protected {
		return contract.ErrInvalid
	}
	return nil
}

func ProtectionRun(ctx context.Context, store repository.InventoryStore, actorID int64, binding oc.Binding, rule contract.TrafficProtection, now time.Time) (entity.Run, error) {
	inactive := contract.ErrProtectionInactive
	if rule.Month != now.UTC().Format("2006-01") || rule.Percent < 1 || rule.Percent > 100 || binding.Partition != "aws" {
		return entity.Run{}, inactive
	}
	schedule, err := store.Schedule(ctx, rule.Schedule.ID)
	if errors.Is(err, contract.ErrNotFound) {
		return entity.Run{}, inactive
	}
	if err != nil {
		return entity.Run{}, err
	}
	if !schedule.Active || schedule.ActorID != actorID || schedule.Version != rule.Schedule.Version {
		return entity.Run{}, inactive
	}
	var input contract.RefreshInput
	if json.Unmarshal([]byte(schedule.Request), &input) != nil {
		return entity.Run{}, contract.ErrUnavailable
	}
	for _, target := range input.Targets {
		if target.ConnectionID != binding.ConnectionID || target.Region != binding.Region || target.Kind != contract.LightsailTraffic || target.StopAtPercent != rule.Percent {
			continue
		}
		run, err := store.CompletedRun(ctx, rule.SyncStepID, binding.Fingerprint)
		if err != nil {
			return entity.Run{}, err
		}
		if run == nil || run.ConnectionID != binding.ConnectionID || run.FinishedAt == nil || run.StartedAt.UTC().Format("2006-01") != rule.Month {
			return entity.Run{}, inactive
		}
		return *run, nil
	}
	return entity.Run{}, inactive
}

func ThresholdReached(row entity.TrafficProtectionTotal, percent int) bool {
	if row.AllowanceBytes <= 0 || row.BytesIn < 0 || row.BytesOut < 0 || percent < 1 || percent > 100 {
		return false
	}
	// Divide before multiplying and compare without adding both byte counts.
	p := int64(percent)
	limit := row.AllowanceBytes/100*p + (row.AllowanceBytes%100*p+99)/100
	return row.BytesIn >= limit || row.BytesOut >= limit-row.BytesIn
}
