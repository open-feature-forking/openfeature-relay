package flagdgrpc

import (
	"errors"
	"testing"
	"time"

	syncv1grpc "buf.build/gen/go/open-feature/flagd/grpc/go/flagd/sync/v1/syncv1grpc"
	v1 "buf.build/gen/go/open-feature/flagd/protocolbuffers/go/flagd/sync/v1"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// breakingStream delivers one payload, then fails with UNAVAILABLE once broken is closed.
type breakingStream struct {
	syncv1grpc.FlagSyncService_SyncFlagsClient
	flags  string
	broken chan struct{}
	sent   bool
}

func (s *breakingStream) Recv() (*v1.SyncFlagsResponse, error) {
	if !s.sent {
		s.sent = true
		return &v1.SyncFlagsResponse{FlagConfiguration: s.flags}, nil
	}
	<-s.broken
	return nil, status.Error(codes.Unavailable, "upstream went away")
}

// TestUpstreamOutageKeepsLastAcceptedFlags covers UC-023 A3: the source holds no flags itself, it hands every accepted
// payload to the runtime, which keeps the last one until another arrives. So while the upstream is down the source must
// send nothing (an empty or partial payload would replace the flags), stay ready, keep retrying, and send the
// payload of the returned upstream.
func TestUpstreamOutageKeepsLastAcceptedFlags(t *testing.T) {
	const before, after = `{"flags":{"a":{}}}`, `{"flags":{"b":{}}}`
	first := &breakingStream{flags: before, broken: make(chan struct{})}
	returned := &breakingStream{flags: after, broken: make(chan struct{})}
	down := errors.New("connection refused")
	failOpen := func() (syncv1grpc.FlagSyncService_SyncFlagsClient, error) { return nil, down }
	client := &scriptedSyncClient{steps: []func() (syncv1grpc.FlagSyncService_SyncFlagsClient, error){
		func() (syncv1grpc.FlagSyncService_SyncFlagsClient, error) { return first, nil },
		failOpen, failOpen, failOpen,
		func() (syncv1grpc.FlagSyncService_SyncFlagsClient, error) { return returned, nil },
	}}

	ticks := make(chan time.Time)
	s := defaultSync("host:8013")
	s.client = client
	s.after = func(time.Duration) <-chan time.Time { return ticks }
	data := make(chan sync.DataSync, 16)
	syncInBackground(t, s, data)
	t.Cleanup(func() { close(returned.broken) }) // runs before the stop of Sync, which waits for the stream

	receive := func() sync.DataSync {
		t.Helper()
		select {
		case d := <-data:
			return d
		case <-time.After(5 * time.Second):
			t.Fatal("no payload within 5s")
			return sync.DataSync{}
		}
	}
	require.Equal(t, before, receive().FlagData, "the accepted flags")
	require.Eventually(t, s.IsReady, 5*time.Second, 5*time.Millisecond)

	close(first.broken)
	// each tick releases one attempt to open the stream; the attempts fail while the upstream is down
	for attempt := 2; attempt <= 4; attempt++ {
		ticks <- time.Time{}
		require.Eventually(t, func() bool { return int(client.calls.Load()) >= attempt }, 5*time.Second, 5*time.Millisecond)
		require.Empty(t, data, "attempt %d: the source sends nothing that would replace the accepted flags", attempt)
		require.True(t, s.IsReady(), "attempt %d: the source stays ready", attempt)
	}

	ticks <- time.Time{}
	require.Equal(t, after, receive().FlagData, "the source syncs again once the stream returns")
	require.True(t, s.IsReady())
}
