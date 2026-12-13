package runtime

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
	"github.com/open-feature-forking/openfeature-relay/runtime/internal/officialset"
	"github.com/open-feature-forking/openfeature-relay/telemetry/otel/oteltest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
)

// TestSourceCredentialsStayOutOfSpansAndLogs delivers flags from a source whose URI holds a password and a token:
// the runtime keys the source on the URI as it is, and shows it everywhere else without them.
func TestSourceCredentialsStayOutOfSpansAndLogs(t *testing.T) {
	const source = "https://user:pa55word@flags.example/f.json?token=tok3n&X-Amz-Signature=s1gnature"
	log, logs := observedLogger()
	flagStore, err := store.NewStore(log, []string{source})
	require.NoError(t, err)
	runtime := Runtime{
		DefaultFormat:   flagdformat.NewFormat(flagStore, log),
		Logger:          log,
		Bus:             events.NewBus(),
		Telemetry:       spanRecorder,
		sourceReadiness: map[string]bool{source: false},
	}
	spanRecorder.Reset()

	runtime.updateAndEmit(coresync.DataSync{FlagData: `{"flags":{}}`, Source: source})
	runtime.updateAndEmit(coresync.DataSync{FlagData: `{"flags": {"a": {"state": "ENABLED", "variants": {}, "defaultVariant": "on"}}`, Source: source})

	require.True(t, runtime.sourceReadiness[source], "the source is still keyed on its URI as configured")
	shown := renderSpans(spanRecorder.Ended())
	require.Contains(t, shown, "feature_flag.source=https://flags.example/f.json}")
	for _, entry := range logs.All() {
		shown += "\n" + entry.Message
		for _, field := range entry.Context {
			shown += " " + field.String
		}
	}
	require.Contains(t, shown, "https://flags.example/f.json", "the source is still named")
	for _, value := range []string{"pa55word", "tok3n", "s1gnature"} {
		require.False(t, strings.Contains(shown, value), "%q reached a span or a log line:\n%s", value, shown)
	}
}

// TestChangeEventNamesTheSourceWithoutCredentials: the event goes to every subscriber, a webhook included.
func TestChangeEventNamesTheSourceWithoutCredentials(t *testing.T) {
	const source = "https://user:pa55word@flags.example/f.json?token=tok3n"
	log, _ := observedLogger()
	flagStore, err := store.NewStore(log, []string{source})
	require.NoError(t, err)
	bus := events.NewBus()
	delivered := deliveredSources(t, bus)
	runtime := Runtime{
		DefaultFormat: flagdformat.NewFormat(flagStore, log), Logger: log, Bus: bus,
		sourceReadiness: map[string]bool{source: false},
	}

	runtime.updateAndEmit(coresync.DataSync{FlagData: `{"flags": {"bool-flag": {"state": "ENABLED", "variants": {"on": true, "off": false}, "defaultVariant": "on"}}}`, Source: source})

	require.Equal(t, []string{"https://flags.example/f.json"}, delivered())
}

// fixedTelemetry hands the runtime a provider the test reads afterwards.
type fixedTelemetry struct{ provider telemetry.Provider }

func (fixedTelemetry) Type() string { return "otel" }
func (f fixedTelemetry) Create(context.Context, telemetry.Settings) (telemetry.Provider, error) {
	return f.provider, nil
}

// TestNoSourceCredentialLeavesTheRuntime configures two http sources with a marker password and a marker token in the
// URI, one that answers and one that does not, and drives startup, a failed fetch, a delivery with its event and its
// metrics, and a rejected delivery. Nothing the runtime logs, records, publishes or returns may hold a marker. The
// flag sync error that names two sources is pinned in service/flag-sync, which this module does not import.
func TestNoSourceCredentialLeavesTheRuntime(t *testing.T) {
	const password, token = "MARKER-PASSWORD-7f3a", "MARKER-TOKEN-9c1d"
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(changeFlags))
	}))
	t.Cleanup(served.Close)
	withCredentials := func(base, path string) string {
		u, err := url.Parse(base)
		require.NoError(t, err)
		return "http://user:" + password + "@" + u.Host + path + "?token=" + token + "&X-Amz-Signature=" + token
	}
	up := withCredentials(served.URL, "/up.json")
	down := withCredentials("http://127.0.0.1:1", "/down.json")

	cfg := characterizedConfig(t, newPorts(t))
	cfg.SyncProviders = []coresync.SourceConfig{{URI: up, Provider: "http"}, {URI: down, Provider: "http"}}
	recorder := telemetrytest.New()
	core, logs := observer.New(zap.DebugLevel)
	components := officialset.Components()
	components.Telemetry = fixedTelemetry{recorder}
	rt, err := FromConfig(logger.NewLogger(zap.New(core), false), "test", cfg, listening(components))
	require.NoError(t, err)
	changes := rt.Bus.Subscribe(events.SubscribeOptions{Kinds: []events.Kind{events.KindConfigurationChange}, Buffer: 16})
	t.Cleanup(changes.Close)

	ctx, stop := context.WithCancel(context.Background())
	finished := make(chan struct{})
	go func() { _ = rt.start(ctx); close(finished) }()
	t.Cleanup(func() { stop(); <-finished })

	change, ok := nextChange(t, changes)
	require.True(t, ok, "the served source delivers")
	require.Equal(t, served.URL+"/up.json", change.Source,
		"the event names the source without its credentials")
	require.Eventually(t, func() bool {
		return logs.FilterMessageSnippet("failed").Len() > 0 || logs.FilterMessageSnippet("retrying").Len() > 0
	}, 10*time.Second, 50*time.Millisecond, "the unreachable source logs its failed fetch")
	rt.updateAndEmit(coresync.DataSync{FlagData: `{"flags": {"a": {"state": "ENABLED", "variants": {}, "defaultVariant": "on"}}`, Source: up})

	var seen strings.Builder
	for _, entry := range logs.All() {
		seen.WriteString(entry.Message + "\n")
		for _, field := range entry.Context {
			seen.WriteString(field.Key + "=" + field.String + fmt.Sprint(field.Interface) + "\n")
		}
	}
	seen.WriteString(renderSpans(recorder.Ended()))
	metrics, err := recorder.Collect(context.Background())
	require.NoError(t, err)
	seen.WriteString(fmt.Sprintf("%+v", metrics))
	seen.WriteString(fmt.Sprintf("%+v", change))
	for _, marker := range []string{password, token} {
		require.False(t, strings.Contains(seen.String(), marker), "%s reached a log line, span, metric or event:\n%s", marker, seen.String())
	}
	require.Contains(t, seen.String(), "127.0.0.1:1/down.json", "the failed source is still named")
}
