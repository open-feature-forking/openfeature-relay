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
	const port = 18283
	eval := mock.NewMockIEvaluator(gomock.NewController(t))
	eval.EXPECT().ResolveAllValues(gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]evaluator.AnyValue{}, model.Metadata{}, nil).AnyTimes()

	svc, err := NewOfrepService(eval, nil, []string{"*"}, SvcConfiguration{
		Logger: logger.NewLogger(nil, false), Port: port, ServiceName: testServiceName,
	}, nil, nil)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = svc.Start(ctx) }()

	var conn net.Conn
	require.Eventually(t, func() bool {
		conn, err = net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		return err == nil
	}, 5*time.Second, 50*time.Millisecond)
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
