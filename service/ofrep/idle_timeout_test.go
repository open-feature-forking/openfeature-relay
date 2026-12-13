package ofrep

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	mock "github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator/mock"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// A keep-alive connection between two requests outlives the server's ReadTimeout (#370, item 1): clients idle
// between evaluations must not be sent away every 5 s.
func TestIdleKeepAliveConnectionOutlivesReadTimeout(t *testing.T) {
	eval := mock.NewMockIEvaluator(gomock.NewController(t))
	eval.EXPECT().ResolveAllValues(gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]evaluator.AnyValue{}, model.Metadata{}, nil).AnyTimes()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	svc, err := NewOfrepService(eval, nil, []string{"*"}, SvcConfiguration{
		Logger: logger.NewLogger(nil, false), ServiceName: testServiceName,
		Listen: func(string, string) (net.Listener, error) { return lis, nil },
	}, nil, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan error, 1)
	go func() { started <- svc.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-started)
	})

	conn, err := net.Dial("tcp", lis.Addr().String())
	require.NoError(t, err)
	defer conn.Close()
	reader := bufio.NewReader(conn)

	request := func() error {
		if _, err := fmt.Fprintf(conn, "POST /ofrep/v1/evaluate/flags HTTP/1.1\r\nHost: x\r\nContent-Length: 0\r\n\r\n"); err != nil {
			return err
		}
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
	require.NoError(t, request())

	// longer than the 5 s ReadTimeout
	time.Sleep(7 * time.Second)

	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
	require.NoError(t, request(), "the server closed the idle connection")
}
