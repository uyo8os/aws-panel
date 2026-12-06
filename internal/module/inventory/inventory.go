package inventory

import (
	"context"

	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/infra/clock"
	"github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/awsapi"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/executor"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/repo"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/scope"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/service"
	"github.com/uyo8os/aws-panel/internal/module/inventory/internal/source"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/repository"
	"github.com/uyo8os/aws-panel/internal/repository/kernel"
)

type Deps = service.Deps
type ExecutorDeps = executor.Deps
type Cloud = source.Cloud
type FetchRequest = source.Request
type Snapshot = source.Snapshot
type FetchedResource = source.Resource
type Service interface {
	Overview(context.Context, int64) ([]contract.Observation, error)
	Traffic(ctx context.Context, actorID int64, accountID, region string) (contract.TrafficOverview, error)
	Options(context.Context, int64) (contract.Options, error)
	Resources(context.Context, int64, contract.Filter) (contract.ResourceList, error)
	Scopes(context.Context, int64, contract.Filter) (contract.ScopeList, error)
	Resource(context.Context, int64, string) (contract.ResourceDetail, error)
	Refresh(context.Context, int64, contract.RefreshRequest, auth.RequestMeta) (oc.Job, error)
	Schedules(context.Context, int64, int) (contract.ScheduleList, error)
	Schedule(context.Context, int64, string) (contract.Schedule, error)
	SaveSchedule(context.Context, int64, string, contract.ScheduleRequest, auth.RequestMeta) (contract.Schedule, error)
	DeleteSchedule(context.Context, int64, string, int64, auth.RequestMeta) error
	Tick(context.Context) error
}

func New(deps Deps) Service { return service.New(deps) }
func NewExecutor(deps ExecutorDeps) oc.Executor {
	if deps.Cloud == nil {
		deps.Cloud = awsapi.Cloud{}
	}
	return executor.New(deps)
}
func NewCloud() Cloud { return awsapi.Cloud{} }

func TrafficStopGuard(store repository.InventoryStore) func(context.Context, int64, oc.Binding, contract.TrafficProtection, string) error {
	return func(ctx context.Context, actorID int64, binding oc.Binding, rule contract.TrafficProtection, arn string) error {
		run, err := scope.ProtectionRun(ctx, store, actorID, binding, rule, clock.Now())
		if err != nil {
			return err
		}
		rows, err := store.TrafficProtectionTotals(ctx, run, binding.AccountID, binding.Region, rule.Month+"-01", arn)
		if err != nil {
			return err
		}
		if len(rows) != 1 || !scope.ThresholdReached(rows[0], rule.Percent) {
			return contract.ErrProtectionInactive
		}
		return nil
	}
}

func NewRepository(connection kernel.Connection, audit kernel.AuditFactory, guard kernel.ExecutionGuardFactory) repository.InventoryStore {
	return repo.New(connection, audit, guard)
}
