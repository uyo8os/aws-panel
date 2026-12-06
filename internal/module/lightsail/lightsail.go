package lightsail

import (
	"context"

	"github.com/uyo8os/aws-panel/internal/auth"
	"github.com/uyo8os/aws-panel/internal/module/addresses"
	ic "github.com/uyo8os/aws-panel/internal/module/inventory/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/awsapi"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/repo"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/service"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/source"
	oc "github.com/uyo8os/aws-panel/internal/module/operations/contract"
	"github.com/uyo8os/aws-panel/internal/repository"
	"github.com/uyo8os/aws-panel/internal/repository/kernel"
)

type Deps = service.Deps
type ExecutorDeps = service.ExecutorDeps
type LifecycleExecutorDeps = service.LifecycleExecutorDeps
type Cloud = source.Cloud
type CatalogueParts = source.CatalogueParts
type FirewallCloud = source.FirewallCloud
type Instance = source.Instance
type Operation = source.Operation
type Created = source.Created
type Service interface {
	Regions(context.Context, int64, string, ...bool) (contract.Regions, error)
	Options(context.Context, int64) (contract.Options, error)
	Catalogue(context.Context, int64, string, string, ...bool) (contract.Catalogue, error)
	Prepare(context.Context, int64, contract.CreateRequest) (contract.Preview, error)
	Plan(context.Context, int64, string) (contract.Preview, error)
	Submit(context.Context, int64, string, string, auth.RequestMeta) (oc.Job, error)
	PrepareLifecycle(context.Context, int64, contract.LifecycleRequest) (contract.LifecyclePreview, error)
	LifecyclePlan(context.Context, int64, string) (contract.LifecyclePreview, error)
	SubmitLifecycle(context.Context, int64, string, string, auth.RequestMeta) (oc.Job, error)
	EnqueueTrafficStop(context.Context, int64, oc.Binding, ic.TrafficProtection, string, string) (bool, error)
}

func New(deps Deps) Service {
	if deps.Cloud == nil {
		deps.Cloud = awsapi.Cloud{}
	}
	return service.New(deps)
}
func NewExecutor(deps ExecutorDeps) oc.Executor {
	if deps.AddressCloud == nil {
		deps.AddressCloud = addresses.NewCloud()
	}
	if deps.Cloud == nil {
		deps.Cloud = awsapi.Cloud{}
	}
	return service.NewExecutor(deps)
}

func NewLifecycleExecutor(deps LifecycleExecutorDeps) oc.Executor {
	if deps.Cloud == nil {
		deps.Cloud = awsapi.Cloud{}
	}
	return service.NewLifecycleExecutor(deps)
}

func NewTrafficStopExecutor(deps LifecycleExecutorDeps) oc.Executor {
	if deps.Cloud == nil {
		deps.Cloud = awsapi.Cloud{}
	}
	return service.NewTrafficStopExecutor(deps)
}

func NewCloud() Cloud { return awsapi.Cloud{} }
func NewRepository(connection kernel.Connection, guard kernel.ExecutionGuardFactory) repository.LightsailStore {
	return repo.New(connection, guard)
}
