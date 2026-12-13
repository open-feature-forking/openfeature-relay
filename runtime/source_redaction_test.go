package runtime

import (
	"context"
	"fmt"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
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

// TestChangeEventCarriesTheSourceKey: consumers (startup tracking, OFREP SSE selectors) compare the event with the URI as
// configured; a sink that sends it on shows secret.SourceName.
func TestChangeEventCarriesTheSourceKey(t *testing.T) {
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

	require.Equal(t, []string{source}, delivered(), "the event carries the key startup tracking and selectors compare")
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
	var flakyCalls atomic.Int32
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if flakyCalls.Add(1) > 1 {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(changeFlags))
	}))
	t.Cleanup(flaky.Close)
	up := withCredentials(served.URL, "/up.json")
	down := withCredentials("http://127.0.0.1:1", "/down.json")

	cfg := characterizedConfig(t, newPorts(t))
	cfg.SyncProviders = []coresync.SourceConfig{
		{URI: up, Provider: "http"}, {URI: down, Provider: "http"},
		{URI: withCredentials(flaky.URL, "/flaky.json"), Provider: "http", Interval: 1},
	}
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

	// the sources deliver in any order: wait for the event of the one under test, and keep every event
	var change events.ConfigurationChange
	var delivered []events.ConfigurationChange
	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-changes.C():
				e := ev.(events.ConfigurationChange)
				delivered = append(delivered, e)
				if e.Source == up {
					change = e
				}
			default:
				return change.Source != ""
			}
		}
	}, 15*time.Second, 10*time.Millisecond, "the served source delivers")
	require.Equal(t, up, change.Source, "the event carries the source key as configured")
	require.Eventually(t, func() bool {
		return logs.FilterMessageSnippet("failed").Len() > 0 || logs.FilterMessageSnippet("retrying").Len() > 0
	}, 10*time.Second, 50*time.Millisecond, "the unreachable source logs its failed fetch")
	require.Eventually(t, func() bool {
		for _, entry := range logs.All() {
			if strings.HasPrefix(entry.Message, "fetching ") && strings.Contains(entry.Message, "/flaky.json") {
				return true
			}
		}
		return false
	}, 15*time.Second,
		50*time.Millisecond, "a later fetch of the source that answers once fails and is logged")
	rt.updateAndEmit(coresync.DataSync{FlagData: `{"flags": {"a": {"state": "ENABLED", "variants": {}, "defaultVariant": "on"}}`, Source: up})

	var seen strings.Builder
	for _, entry := range logs.All() {
		seen.WriteString(entry.Message + "\n")
		for _, field := range entry.Context {
			seen.WriteString(field.Key + "=" + field.String + fmt.Sprint(field.Interface) + "\n")
		}
	}
	seen.WriteString(renderSpans(recorder.Ended()))
	for _, source := range []string{up, down} { // the error a caller of WaitAccepted gets
		waitCtx, giveUp := context.WithTimeout(context.Background(), 20*time.Millisecond)
		seen.WriteString(fmt.Sprint(rt.WaitAccepted(waitCtx, source, "never")) + "\n")
		giveUp()
		rt.mu.Lock() // a wait that cannot take the lock ends on its context before it reads anything
		lockCtx, lockGiveUp := context.WithTimeout(context.Background(), 20*time.Millisecond)
		seen.WriteString(fmt.Sprint(rt.WaitAccepted(lockCtx, source, "never")) + "\n")
		lockGiveUp()
		rt.mu.Unlock()
	}
	metrics, err := recorder.Collect(context.Background())
	require.NoError(t, err)
	seen.WriteString(fmt.Sprintf("%+v", metrics))
	for _, e := range delivered {
		e.Source = secret.SourceName(e.Source) // what a sink shows
		seen.WriteString(fmt.Sprintf("%+v\n", e))
	}
	for _, marker := range []string{password, token} {
		require.False(t, strings.Contains(seen.String(), marker), "%s reached a log line, span, metric or event:\n%s", marker, seen.String())
	}
	require.Contains(t, seen.String(), "127.0.0.1:1/down.json", "the failed source is still named")
}

// TestSelectorConflictTellsCredentialedSourcesApart serves two sources of a vendor format that differ only in the
// token of their URI. The flag sync error a client gets names both, told apart, and holds neither token; the selector
// a client sends is still the URI as configured.
func TestSelectorConflictTellsCredentialedSourcesApart(t *testing.T) {
	const password, tokenA, tokenB = "MARKER-PASSWORD-7f3a", "MARKER-TOKEN-A-1b2c", "MARKER-TOKEN-B-3d4e"
	served := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	t.Cleanup(served.Close)
	u, err := url.Parse(served.URL)
	require.NoError(t, err)
	source := func(token string) string {
		return "http://user:" + password + "@" + u.Host + "/vendor.json?token=" + token
	}

	cfg := characterizedConfig(t, newPorts(t))
	cfg.SyncProviders = []coresync.SourceConfig{
		{URI: source(tokenA), Provider: "http", Format: "versioned"},
		{URI: source(tokenB), Provider: "http", Format: "versioned"},
	}
	components := officialset.Components()
	components.ConfigurationFormats = append(components.ConfigurationFormats, versionedFactory{})
	startRuntimeWith(t, cfg, components)

	get := func(selector string) (int, string) {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
			fmt.Sprintf("http://127.0.0.1:%d/flagd.sync.v1.FlagSyncService/FetchAllFlags", cfg.SyncServicePort),
			strings.NewReader(`{}`))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Flagd-Configuration-Format", "versioned")
		if selector != "" {
			req.Header.Set("Flagd-Selector", selector)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}

	status, body := get("")
	require.Equal(t, http.StatusBadRequest, status, body)
	for _, marker := range []string{password, tokenA, tokenB} {
		require.NotContains(t, body, marker)
	}
	require.Contains(t, body, "(source 1)")
	require.Contains(t, body, "(source 2)")

	status, body = get("source=" + source(tokenA))
	require.NotEqual(t, http.StatusNotFound, status, "the URI as configured selects its source: %s", body)
	require.NotContains(t, body, "documents match")
}
