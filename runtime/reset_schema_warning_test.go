package runtime

import (
	"context"
	"testing"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// #431: under --debug a source that delivers the same document again logs no new schema warning, but the reload of a
// Reset logs it as the start did: the store is empty again, as after the start.
func TestResetLogsTheSchemaWarningAgainUnderDebug(t *testing.T) {
	const broken = `{"flags":{"f":{"defaultVariant":"on","variants":{"on":true,"off":false}}}}` // no state
	core, logs := observer.New(zapcore.DebugLevel)
	debug := logger.NewLogger(zap.New(core), false)
	a := newFakeSource("a", broken, "v1")
	r := newResettableWith(t, func(st *store.Store, _ *logger.Logger) configformat.ConfigurationFormat {
		return flagdformat.NewFormat(st, debug)
	}, a)
	warnings := func() int { return logs.FilterMessageSnippet("does not conform to the schema").Len() }
	require.Equal(t, 1, warnings(), "the start logs the warning")

	ctx, cancel := context.WithTimeout(context.Background(), resetTimeout)
	defer cancel()
	require.NoError(t, r.rt.Reset(ctx))
	require.Equal(t, 2, warnings(), "the reload of a Reset logs the warning again")
}
