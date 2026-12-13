//go:build unix

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/panics"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
	"github.com/open-feature-forking/openfeature-relay/runtime/internal/officialset"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// panickyFactory is a vendor format whose Accept panics on the delivery "boom", after it has applied the delivery
// "one" to the store.
type panickyFactory struct{}

func (panickyFactory) Type() string { return "panicky" }

func (panickyFactory) Create(s configformat.Settings) (configformat.ConfigurationFormat, error) {
	return panickyFormat{versionedFormat{store: s.Store}}, nil
}

type panickyFormat struct{ versionedFormat }

func (panickyFormat) Type() string { return "panicky" }

func (f panickyFormat) Accept(ctx context.Context, in configformat.Input) (configformat.Result, error) {
	if in.Data == "boom" {
		panic("vendor format bug")
	}
	return f.versionedFormat.Accept(ctx, in)
}

// countingTelemetry counts what the runtime records in the panics metric, by component.
type countingTelemetry struct {
	telemetry.Provider
	mu     sync.Mutex
	counts map[string]int
}

func (c *countingTelemetry) Meter(scope string) telemetry.Meter {
	return countingMeter{Meter: c.Provider.Meter(scope), c: c}
}

func (c *countingTelemetry) count(component string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[component]
}

type countingMeter struct {
	telemetry.Meter
	c *countingTelemetry
}

func (m countingMeter) Int64Counter(name string, opts ...telemetry.InstrumentOption) telemetry.Int64Counter {
	inner := m.Meter.Int64Counter(name, opts...)
	if name != panics.Metric {
		return inner
	}
	return countingCounter{c: m.c}
}

type countingCounter struct{ c *countingTelemetry }

func (cc countingCounter) Add(_ context.Context, _ int64, attrs ...telemetry.Attribute) {
	cc.c.mu.Lock()
	defer cc.c.mu.Unlock()
	for _, a := range attrs {
		if a.Key == "component" {
			cc.c.counts[a.Value.AsString()]++
		}
	}
}

// TestPanickingAcceptIsARejectedDelivery: a format that panics in Accept is a rejected delivery. The process lives,
// the panic is logged once with its stack and counted, the flags of the source stay, the delivery goroutine goes on,
// and readiness follows the rules of a rejected delivery (a source that never delivered is not ready).
func TestPanickingAcceptIsARejectedDelivery(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor.json")
	require.NoError(t, os.WriteFile(vendor, []byte(`{}`), 0o600))
	cfg := characterizedConfig(t, newPorts(t))
	cfg.SyncProviders = []coresync.SourceConfig{{URI: vendor, Provider: "file", Format: "panicky"}}

	core, logs := observer.New(zapcore.DebugLevel)
	rt, err := FromConfig(logger.NewLogger(zap.New(core), false), "test", cfg, listening(Components{
		Sync:                 officialset.Components().Sync,
		ConfigurationFormats: append(officialset.Components().ConfigurationFormats, panickyFactory{}),
		Evaluators:           officialset.Components().Evaluators,
	}))
	require.NoError(t, err)
	counted := &countingTelemetry{Provider: telemetry.Noop(), counts: map[string]int{}}
	rt.Telemetry = counted

	rt.updateAndEmit(coresync.DataSync{Source: vendor, FlagData: "boom", Version: "v1"})

	require.False(t, rt.initialized.Load(), "a delivery that panicked did not make the source ready")
	require.Equal(t, 1, counted.count(panics.ConfigurationFormat))
	entries := logs.FilterMessageSnippet("vendor format bug").All()
	require.Len(t, entries, 1, "the panic is logged once")
	require.Contains(t, entries[0].Message, "panic_containment_test.go", "with its stack")
	rt.mu.Lock()
	require.Equal(t, "v1", rt.rejected[vendor].version, "WaitAccepted sees the delivery as rejected")
	rt.mu.Unlock()

	// the lock is released and the delivery goroutine's next delivery is accepted
	rt.updateAndEmit(coresync.DataSync{Source: vendor, FlagData: "one", Version: "v2"})
	require.True(t, rt.initialized.Load())
	require.Equal(t, 1, counted.count(panics.ConfigurationFormat))

	// a panic after a good delivery keeps the flags it delivered
	rt.updateAndEmit(coresync.DataSync{Source: vendor, FlagData: "boom", Version: "v3"})
	docs := rt.store.Documents("versioned", vendor)
	require.Len(t, docs, 1)
	require.Equal(t, "one", docs[0].Version)
	require.True(t, rt.initialized.Load(), "the source was ready and stays so, as after any rejected delivery")
	require.Equal(t, 2, counted.count(panics.ConfigurationFormat))
}
