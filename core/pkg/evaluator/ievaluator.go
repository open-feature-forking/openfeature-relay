package evaluator

import (
	"context"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
)

type AnyValue struct {
	Value interface{}
	// HasValue is set when the evaluation produced Value, with a variant or without one. A result with neither
	// HasValue nor a variant has no value: the caller keeps its code default.
	HasValue bool
	Variant  string
	Reason   string
	FlagKey  string
	Metadata model.Metadata
	Error    error
}

func NewAnyValue(
	value interface{}, variant string, reason string, flagKey string, metadata model.Metadata,
	err error,
) AnyValue {
	return AnyValue{
		Value:    value,
		Variant:  variant,
		Reason:   reason,
		FlagKey:  flagKey,
		Metadata: metadata,
		Error:    err,
	}
}

// ValueResolver is implemented by a resolver that tells a resolution without a value from a resolution with a
// value and no variant, which an engine such as the Flagsmith one returns. A caller that needs the difference
// uses it when the resolver offers it, and takes no variant for no value otherwise.
type ValueResolver interface {
	ResolveBooleanWithValue(ctx context.Context, reqID string, flagKey string, context map[string]any) (
		value bool, variant string, reason string, metadata model.Metadata, hasValue bool, err error)
	ResolveStringWithValue(ctx context.Context, reqID string, flagKey string, context map[string]any) (
		value string, variant string, reason string, metadata model.Metadata, hasValue bool, err error)
	ResolveIntWithValue(ctx context.Context, reqID string, flagKey string, context map[string]any) (
		value int64, variant string, reason string, metadata model.Metadata, hasValue bool, err error)
	ResolveFloatWithValue(ctx context.Context, reqID string, flagKey string, context map[string]any) (
		value float64, variant string, reason string, metadata model.Metadata, hasValue bool, err error)
	ResolveObjectWithValue(ctx context.Context, reqID string, flagKey string, context map[string]any) (
		value map[string]any, variant string, reason string, metadata model.Metadata, hasValue bool, err error)
}

// ValueResolverOf is r's ValueResolver, or one for which no variant means no value.
func ValueResolverOf(r IResolver) ValueResolver {
	if vr, ok := r.(ValueResolver); ok {
		return vr
	}
	return variantValues{r}
}

type variantValues struct{ IResolver }

func (v variantValues) ResolveBooleanWithValue(ctx context.Context, reqID, flagKey string, evalCtx map[string]any) (bool, string, string, model.Metadata, bool, error) {
	value, variant, reason, metadata, err := v.ResolveBooleanValue(ctx, reqID, flagKey, evalCtx)
	return value, variant, reason, metadata, variant != "", err
}

func (v variantValues) ResolveStringWithValue(ctx context.Context, reqID, flagKey string, evalCtx map[string]any) (string, string, string, model.Metadata, bool, error) {
	value, variant, reason, metadata, err := v.ResolveStringValue(ctx, reqID, flagKey, evalCtx)
	return value, variant, reason, metadata, variant != "", err
}

func (v variantValues) ResolveIntWithValue(ctx context.Context, reqID, flagKey string, evalCtx map[string]any) (int64, string, string, model.Metadata, bool, error) {
	value, variant, reason, metadata, err := v.ResolveIntValue(ctx, reqID, flagKey, evalCtx)
	return value, variant, reason, metadata, variant != "", err
}

func (v variantValues) ResolveFloatWithValue(ctx context.Context, reqID, flagKey string, evalCtx map[string]any) (float64, string, string, model.Metadata, bool, error) {
	value, variant, reason, metadata, err := v.ResolveFloatValue(ctx, reqID, flagKey, evalCtx)
	return value, variant, reason, metadata, variant != "", err
}

func (v variantValues) ResolveObjectWithValue(ctx context.Context, reqID, flagKey string, evalCtx map[string]any) (map[string]any, string, string, model.Metadata, bool, error) {
	value, variant, reason, metadata, err := v.ResolveObjectValue(ctx, reqID, flagKey, evalCtx)
	return value, variant, reason, metadata, variant != "", err
}

/*
IEvaluator is an extension of IResolver, allowing storage updates and retrievals
*/
type IEvaluator interface {
	SetState(payload sync.DataSync) error
	IResolver
}

// IResolver focuses on resolving of the known flags
type IResolver interface {
	ResolveBooleanValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) (value bool, variant string, reason string, metadata model.Metadata, err error)
	ResolveStringValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) (
		value string, variant string, reason string, metadata model.Metadata, err error)
	ResolveIntValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) (
		value int64, variant string, reason string, metadata model.Metadata, err error)
	ResolveFloatValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) (
		value float64, variant string, reason string, metadata model.Metadata, err error)
	ResolveObjectValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) (
		value map[string]any, variant string, reason string, metadata model.Metadata, err error)
	ResolveAsAnyValue(
		ctx context.Context,
		reqID string,
		flagKey string,
		context map[string]any) AnyValue
	ResolveAllValues(
		ctx context.Context,
		reqID string,
		context map[string]any) (resolutions []AnyValue, metadata model.Metadata, err error)
}
