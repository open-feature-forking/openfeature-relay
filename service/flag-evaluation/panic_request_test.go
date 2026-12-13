package service

import (
	"bytes"
	"context"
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
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/structpb"
)

// TestPanicInAnEvaluationFailsOnlyThatRequest characterizes today's behaviour: the endpoint is served by net/http,
// which recovers a handler's panic per request (HTTP/1.1 and HTTP/2 alike), so one panicking evaluation closes its
// request or stream and the process, the listener and the next request stay.
func TestPanicInAnEvaluationFailsOnlyThatRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	eval := mock.NewMockIEvaluator(ctrl)
	calls := 0
	eval.EXPECT().ResolveBooleanValue(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, string, string, map[string]any) (bool, string, string, map[string]any, error) {
			calls++
			if calls%2 == 1 {
				panic("evaluator bug")
			}
			return true, "on", "STATIC", nil, nil
		}).AnyTimes()

	svc := NewConnectService(logger.NewLogger(nil, false), eval, nil, nil)
	svc.setupHandler(iservice.Configuration{ServiceName: "panics", ReadinessProbe: func() bool { return true }})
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
		if err == nil {
			resp.Body.Close()
			require.NotEqual(t, http.StatusOK, resp.StatusCode)
		}
		resp, err = post()
		require.NoError(t, err, "the listener is up for the next request")
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
}
