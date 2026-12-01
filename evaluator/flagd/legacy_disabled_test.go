package flagd_test

import (
	"context"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	flagdEvaluator "github.com/open-feature-forking/openfeature-relay/evaluator/flagd"
	"github.com/stretchr/testify/require"
)

// On the legacy protocol, a rule that resolves to no variant with the reason DISABLED is a null result, which is
// FLAG_NOT_FOUND without a defaultVariant, and only a flag whose state is DISABLED is disabled.
func TestLegacyDisabledReasonFromARuleIsNotADisabledFlag(t *testing.T) {
	const flags = `{"flags": {
		"by-rule": {"state": "ENABLED", "variants": {"red": "#FF0000"}, "targeting": {"resolve": [null, "DISABLED"]}},
		"by-state": {"state": "DISABLED", "variants": {"red": "#FF0000"}, "defaultVariant": "red"}
	}}`
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"legacy"})
	require.NoError(t, err)
	ev := flagdEvaluator.NewJSON(log, st)
	require.NoError(t, ev.SetState(sync.DataSync{FlagData: flags, Source: "legacy"}))

	legacy := context.WithValue(context.Background(), evaluator.ProtoVersionKey, "v1") //nolint:staticcheck // exported string key

	_, _, reason, _, err := ev.ResolveStringValue(legacy, "", "by-rule", nil)
	require.EqualError(t, err, model.FlagNotFoundErrorCode)
	require.Equal(t, model.ErrorReason, reason)

	_, _, reason, _, err = ev.ResolveStringValue(legacy, "", "by-state", nil)
	require.NoError(t, err)
	require.Equal(t, model.DisabledReason, reason)

	// the current protocol reports the reason the rule supplied
	_, _, reason, _, err = ev.ResolveStringValue(context.Background(), "", "by-rule", nil)
	require.NoError(t, err)
	require.Equal(t, model.DisabledReason, reason)
}
