package awsapi

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/middleware"
	sdk "github.com/aws/aws-sdk-go-v2/service/lightsail"
	lt "github.com/aws/aws-sdk-go-v2/service/lightsail/types"
	"github.com/aws/smithy-go"
	smithymw "github.com/aws/smithy-go/middleware"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/contract"
	"github.com/uyo8os/aws-panel/internal/module/lightsail/internal/source"
)

func (Cloud) Manage(ctx context.Context, cfg aws.Config, action contract.LifecycleAction, name string) (source.OperationReceipt, error) {
	// Lightsail lifecycle APIs have no client token. Reconcile before any retry.
	cfg.Retryer = func() aws.Retryer { return aws.NopRetryer{} }
	client := sdk.NewFromConfig(cfg)
	instance := aws.String(name)
	switch action {
	case contract.StartInstance:
		out, err := client.StartInstance(ctx, &sdk.StartInstanceInput{InstanceName: instance})
		if err != nil {
			return source.OperationReceipt{}, err
		}
		return operationReceipt(out.Operations, out.ResultMetadata), nil
	case contract.StopInstance:
		out, err := client.StopInstance(ctx, &sdk.StopInstanceInput{InstanceName: instance})
		if err != nil {
			return source.OperationReceipt{}, err
		}
		return operationReceipt(out.Operations, out.ResultMetadata), nil
	case contract.RebootInstance:
		out, err := client.RebootInstance(ctx, &sdk.RebootInstanceInput{InstanceName: instance})
		if err != nil {
			return source.OperationReceipt{}, err
		}
		return operationReceipt(out.Operations, out.ResultMetadata), nil
	case contract.TerminateInstance:
		out, err := client.DeleteInstance(ctx, &sdk.DeleteInstanceInput{InstanceName: instance})
		if err != nil {
			return source.OperationReceipt{}, err
		}
		return operationReceipt(out.Operations, out.ResultMetadata), nil
	default:
		return source.OperationReceipt{}, contract.ErrLifecycleInput
	}
}

func (Cloud) Operation(ctx context.Context, cfg aws.Config, id string) (*source.Operation, error) {
	out, err := sdk.NewFromConfig(cfg).GetOperation(ctx, &sdk.GetOperationInput{OperationId: aws.String(id)})
	if err != nil {
		var api smithy.APIError
		if errors.As(err, &api) && api.ErrorCode() == "NotFoundException" {
			return nil, nil
		}
		return nil, err
	}
	if out.Operation == nil {
		return nil, contract.ErrResponse
	}
	result := operation(*out.Operation)
	return &result, nil
}

func operationReceipt(values []lt.Operation, metadata smithymw.Metadata) source.OperationReceipt {
	result := source.OperationReceipt{Operations: make([]source.Operation, 0, len(values))}
	result.RequestID, _ = middleware.GetRequestIDMetadata(metadata)
	for _, value := range values {
		result.Operations = append(result.Operations, operation(value))
	}
	return result
}
