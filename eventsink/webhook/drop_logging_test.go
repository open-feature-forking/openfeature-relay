package webhook_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/eventsink"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/eventsink/webhook"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// TestRefusedWebhookLogsNoURLSecret pins, through the webhook sink and the pipeline, that a delivery that fails to
// connect is logged with the host but without the URL's userinfo, path or query, where the secrets sit.
func TestRefusedWebhookLogsNoURLSecret(t *testing.T) {
	core, logs := observer.New(zapcore.DebugLevel)
	bus := events.NewBus()
	p, err := eventsink.NewPipeline(bus, webhook.Factory{}, eventsink.Settings{
		Logger: logger.NewLogger(zap.New(core), false),
		Config: map[string]any{
			"url":           "http://user:pw@127.0.0.1:1/hook/SECRETPATH?token=SECRETTOKEN",
			"headers":       map[string]any{"Authorization": "Bearer SECRETHEADER"},
			"maxAttempts":   1,
			"flushInterval": "10ms",
		},
	})
	require.NoError(t, err)
	bus.Publish(events.Evaluation{FlagKey: "a", Variant: "on"})
	require.Eventually(t, func() bool {
		return logs.FilterMessage("event sink dropped events").Len() > 0
	}, 5*time.Second, 10*time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, p.Close(ctx))

	lines := logs.All()
	require.NotEmpty(t, lines)
	for _, l := range lines {
		text := l.Message + fmt.Sprint(l.ContextMap())
		for _, secret := range []string{"SECRET", "pw@", "user:", "token="} {
			require.NotContains(t, text, secret, "a log line holds a secret of the webhook URL or header")
		}
	}
	require.Contains(t, fmt.Sprint(logs.FilterMessage("event sink dropped events").All()[0].ContextMap()["error"]), "127.0.0.1:1")
}
