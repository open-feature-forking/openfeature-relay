package eventsink_test

import (
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink/eventsinktest"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// TestRepeatedSinkPanicsAreLoggedOnceInFullAndRedacted: a sink that always panics costs one log line with the
// stack, not one per batch, and the panic value's URI carries neither userinfo nor query.
func TestRepeatedSinkPanicsAreLoggedOnceInFullAndRedacted(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	sink := &fakeSink{fail: func(int) error {
		panic("POST https://user:pw-SECRET@host.example/events?token=TOKSECRET: bug")
	}}
	bus, drops := events.NewBus(), eventsinktest.NewDrops()
	p, err := eventsink.NewPipeline(bus, fakeFactory{sink: sink}, eventsink.Settings{
		Logger: logger.NewLogger(zap.New(core), false), Telemetry: drops, Config: map[string]any{"batchSize": 1},
	}, fast)
	require.NoError(t, err)
	for i := 0; i < 200; i++ {
		bus.Publish(evaluation(i))
	}
	require.Eventually(t, func() bool { return drops.Count(eventsink.ReasonPanic) == 200 }, 5*time.Second, time.Millisecond)
	require.NoError(t, closeWithin(t, p, 5*time.Second))

	entries := logs.FilterLevelExact(zapcore.ErrorLevel).All()
	require.Len(t, entries, 1, "later panics are counted, not logged again within the interval")
	require.Contains(t, entries[0].Message, "string: POST https://host.example/events")
	require.Contains(t, entries[0].Message, "pipeline_test.go", "the first panic comes with its stack")
	for _, e := range logs.All() {
		require.NotContains(t, e.Message, "pw-SECRET")
		require.NotContains(t, e.Message, "TOKSECRET")
	}
}
