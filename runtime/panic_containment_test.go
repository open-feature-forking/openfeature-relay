//go:build unix

package runtime

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	coresync "github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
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
	if strings.HasPrefix(in.Data, "boom") {
		panic("vendor format bug" + strings.TrimPrefix(in.Data, "boom"))
	}
	return f.versionedFormat.Accept(ctx, in)
}

// TestPanickingAcceptEndsTheProcessWithOneRedactedLogLine: a panic in a configuration format's Accept is not
// contained. The format may have committed to the store or hold a lock of its own, and the runtime cannot tell, so
// the process exits non-zero after one log line that names the format and the source, without secrets.
func TestPanickingAcceptEndsTheProcessWithOneRedactedLogLine(t *testing.T) {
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
	var codes []int
	rt.exit = func(code int) { codes = append(codes, code) }

	rt.updateAndEmit(coresync.DataSync{Source: vendor, FlagData: "boom https://user:pw-SECRET@host.example/f?token=TOKSECRET", Version: "v1"})

	require.Equal(t, []int{2}, codes, "the process exits non-zero")
	// (the test's exit returns, so the delivery goes on to log its error; the process would be gone)
	entries := logs.FilterMessageSnippet("panicked on source").All()
	require.Len(t, entries, 1, "one line")
	msg := entries[0].Message
	require.Contains(t, msg, `configuration format "panicky"`)
	require.Contains(t, msg, vendor, "names the source")
	require.Contains(t, msg, "string: vendor format bug https://host.example/f")
	require.Contains(t, msg, "panic_containment_test.go", "with its stack")
	for _, e := range logs.All() {
		require.NotContains(t, e.Message, "pw-SECRET")
		require.NotContains(t, e.Message, "TOKSECRET")
	}
}

// TestWaitAcceptedHonoursItsContextWhileTheRuntimeIsBusy: a delivery that holds r.mu for long does not hold the
// callers of WaitAccepted past their context.
func TestWaitAcceptedHonoursItsContextWhileTheRuntimeIsBusy(t *testing.T) {
	rt, _, source, _ := acceptRuntime(t)
	rt.mu.Lock()
	defer rt.mu.Unlock()

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- rt.WaitAccepted(ctx, source, "v1") }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(3 * time.Second):
		t.Fatal("WaitAccepted blocked on the lock past its context")
	}
}

// TestPanickingAcceptRealExitCode runs the delivery in a child process, the test binary itself, and checks the real
// exit code and what the child wrote: os.Exit(2) after one redacted line, no shutdown hook run.
func TestPanickingAcceptRealExitCode(t *testing.T) {
	if os.Getenv("RELAY_PANIC_CHILD") == "1" {
		panickingAcceptChild(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPanickingAcceptRealExitCode$", "-test.v")
	cmd.Env = append(os.Environ(), "RELAY_PANIC_CHILD=1")
	out, err := cmd.CombinedOutput()

	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit, "the child ends non-zero: %s", out)
	require.Equal(t, 2, exit.ExitCode())
	text := string(out)
	require.Equal(t, 1, strings.Count(text, `panicked on source`), "one line: %s", text)
	require.Contains(t, text, `configuration format \"panicky\"`)
	require.NotContains(t, text, "pw-SECRET")
	require.NotContains(t, text, "TOKSECRET")
	require.NotContains(t, text, "hook ran", "the shutdown hooks do not run")
}

func panickingAcceptChild(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor.json")
	require.NoError(t, os.WriteFile(vendor, []byte(`{}`), 0o600))
	cfg := characterizedConfig(t, newPorts(t))
	cfg.SyncProviders = []coresync.SourceConfig{{URI: vendor, Provider: "file", Format: "panicky"}}
	enc := zap.NewProductionEncoderConfig()
	log := zap.New(zapcore.NewCore(zapcore.NewJSONEncoder(enc), zapcore.AddSync(os.Stderr), zapcore.DebugLevel))
	rt, err := FromConfig(logger.NewLogger(log, false), "test", cfg, listening(Components{
		Sync:                 officialset.Components().Sync,
		ConfigurationFormats: append(officialset.Components().ConfigurationFormats, panickyFactory{}),
		Evaluators:           officialset.Components().Evaluators,
	}))
	require.NoError(t, err)
	rt.onShutdown("probe", func(context.Context) error { os.Stderr.WriteString("hook ran\n"); return nil })
	rt.updateAndEmit(coresync.DataSync{Source: vendor, FlagData: "boom https://user:pw-SECRET@host.example/f?token=TOKSECRET", Version: "v1"})
	t.Fatal("updateAndEmit returned: the process should have exited")
}
