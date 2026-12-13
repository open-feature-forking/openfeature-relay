package service

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	evaluationV2 "buf.build/gen/go/open-feature/flagd/connectrpc/go/flagd/evaluation/v2/evaluationv2connect"
	evalV2 "buf.build/gen/go/open-feature/flagd/protocolbuffers/go/flagd/evaluation/v2"
	"connectrpc.com/connect"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	iservice "github.com/open-feature-forking/openfeature-relay/core/pkg/service"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
)

// stalledClient is an h2c client with a receive window of one byte: a stream it opens takes the first byte the
// server writes and nothing more until it is read, and it is never read.
func stalledClient() *http.Client {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Client{Transport: &http.Transport{
		Protocols: protocols,
		HTTP2:     &http.HTTP2Config{MaxReceiveBufferPerStream: 1},
	}}
}

// An event stream whose client stops reading leaves its handler blocked in a write. A change then fills the
// stream's notification channel, and shutdown's provider_shutdown waited for room on it for good (#360). Serve must
// still return within its budget.
func TestServeReturnsWithinItsBudgetWhileAnEventStreamClientStopsReading(t *testing.T) {
	log := logger.NewLogger(nil, false)
	s, err := store.NewStore(log, []string{"source"})
	require.NoError(t, err)
	svc := NewConnectService(log, nil, s, nil)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	svc.listen = func(string, string) (net.Listener, error) { return lis, nil }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- svc.serveEndpoint(ctx, iservice.Configuration{}) }()

	// the client goes away at the end of the test, which frees a handler that is still blocked
	clientCtx, closeClient := context.WithCancel(context.Background())
	defer closeClient()
	client := evaluationV2.NewServiceClient(stalledClient(), "http://"+lis.Addr().String())
	_, err = client.EventStream(clientCtx, connect.NewRequest(&evalV2.EventStreamRequest{}))
	require.NoError(t, err)

	eventing, ok := svc.eventingConfiguration.(*eventingConfiguration)
	require.True(t, ok)
	var sub *subscription
	require.Eventually(t, func() bool {
		eventing.mu.RLock()
		defer eventing.mu.RUnlock()
		for _, sub = range eventing.subs {
			return true
		}
		return false
	}, 5*time.Second, time.Millisecond, "the event stream subscribes")

	// a stream that reads beside the stalled one still learns of the shutdown
	healthy, err := evaluationV2.NewServiceClient(http.DefaultClient, "http://"+lis.Addr().String()).
		EventStream(clientCtx, connect.NewRequest(&evalV2.EventStreamRequest{}))
	require.NoError(t, err)
	shutdownSeen := make(chan struct{})
	go func() {
		for healthy.Receive() {
			if healthy.Msg().GetType() == string(iservice.Shutdown) {
				close(shutdownSeen)
				return
			}
		}
	}()
	require.Eventually(t, func() bool {
		eventing.mu.RLock()
		defer eventing.mu.RUnlock()
		return len(eventing.subs) == 2
	}, 5*time.Second, time.Millisecond, "the second event stream subscribes")

	// two versions of the flag, so that one is a change whether or not the stream's first result saw the other
	for _, variant := range []string{"on", "off"} {
		s.Update("source", []model.Flag{{
			Key: "f", Source: "source", State: "ENABLED", DefaultVariant: variant,
			Variants: map[string]any{"on": true, "off": false},
		}}, model.Metadata{}, false)
	}
	require.Eventually(t, func() bool { return len(sub.notifier) == cap(sub.notifier) }, 5*time.Second,
		time.Millisecond, "the change waits in the stream's notification channel")

	cancel()
	select {
	case <-served:
	case <-time.After(shutdownBudget + 2*time.Second):
		t.Fatalf("Serve did not return within its budget of %s", shutdownBudget)
	}
	select {
	case <-shutdownSeen:
	case <-time.After(5 * time.Second):
		t.Fatal("the reading stream got no provider_shutdown")
	}
	// an h2c connection is hijacked, so the server cannot close it: the stalled handler, and the provider_shutdown
	// still waiting for it, end once its client leaves
	closeClient()
	require.Eventually(t, func() bool {
		eventing.mu.RLock()
		defer eventing.mu.RUnlock()
		return len(eventing.subs) == 0
	}, 5*time.Second, time.Millisecond, "the subscriptions end")
}
