package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	evaluationV2 "buf.build/gen/go/open-feature/flagd/connectrpc/go/flagd/evaluation/v2/evaluationv2connect"
	evaluationGrpcV2 "buf.build/gen/go/open-feature/flagd/grpc/go/flagd/evaluation/v2/evaluationv2grpc"
	evalV2 "buf.build/gen/go/open-feature/flagd/protocolbuffers/go/flagd/evaluation/v2"
	mock "github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator/mock"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	iservice "github.com/open-feature-forking/openfeature-relay/core/pkg/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
)

// TestPanicInAnEvaluationFailsOnlyThatRequest: one panicking evaluation fails its request with 500 and no panic
// text, and the process, the listener and the next request stay (net/http recovers a handler's panic itself, but
// logs the raw value to standard error). The panic is logged once through the relay's logger, with URIs redacted.
func TestPanicInAnEvaluationFailsOnlyThatRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	eval := mock.NewMockIEvaluator(ctrl)
	calls := 0
	eval.EXPECT().ResolveBooleanValue(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, string, string, map[string]any) (bool, string, string, map[string]any, error) {
			calls++
			if calls%2 == 1 {
				panic("evaluator bug GET https://user:pw-SECRET@host.example/f?token=TOKSECRET")
			}
			return true, "on", "STATIC", nil, nil
		}).AnyTimes()

	core, logs := observer.New(zapcore.DebugLevel)
	svc := NewConnectService(logger.NewLogger(zap.New(core), false), eval, nil, nil)
	svc.setupHandler(iservice.Configuration{ServiceName: "panics", ReadinessProbe: func() bool { return true }})
	require.NotNil(t, svc.server.ErrorLog, "net/http reports through the relay's logger")
	srv := httptest.NewServer(svc.server.Handler)
	srv.Config.ErrorLog = nil
	defer srv.Close()

	t.Run("gRPC over h2c", func(t *testing.T) {
		calls = 0
		conn, err := grpc.NewClient(strings.TrimPrefix(srv.URL, "http://"), grpc.WithTransportCredentials(insecure.NewCredentials()))
		require.NoError(t, err)
		defer conn.Close()
		client := evaluationGrpcV2.NewServiceClient(conn)
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()

		_, err = client.ResolveBoolean(ctx, &evalV2.ResolveBooleanRequest{FlagKey: "f", Context: &structpb.Struct{}})
		require.Error(t, err, "the request that panicked fails")
		res, err := client.ResolveBoolean(ctx, &evalV2.ResolveBooleanRequest{FlagKey: "f", Context: &structpb.Struct{}})
		require.NoError(t, err, "the next request on the same connection is served")
		require.True(t, res.GetValue())
	})

	t.Run("connect over HTTP/1.1", func(t *testing.T) {
		calls = 0
		post := func() (*http.Response, error) {
			return http.Post(srv.URL+evaluationV2.ServiceResolveBooleanProcedure, "application/json", bytes.NewBufferString(`{"flagKey":"f"}`))
		}
		resp, err := post()
		require.NoError(t, err)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.Equal(t, http.StatusInternalServerError, resp.StatusCode)
		require.NotContains(t, string(body), "SECRET")
		require.NotContains(t, string(body), "evaluator bug")
		for _, e := range logs.All() {
			require.NotContains(t, e.Message, "pw-SECRET")
			require.NotContains(t, e.Message, "TOKSECRET")
		}
		require.NotEmpty(t, logs.FilterMessageSnippet("panicked").All(), "the panic is logged through the relay's logger")
		resp, err = post()
		require.NoError(t, err, "the listener is up for the next request")
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
}
