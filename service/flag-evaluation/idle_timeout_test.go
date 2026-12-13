package service

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	iservice "github.com/open-feature-forking/openfeature-relay/core/pkg/service"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
)

// A connection without a stream outlives the server's ReadTimeout (#370, item 1): RPC-mode clients idle between
// evaluations must not be sent away every 5 s.
func TestIdleConnectionOutlivesReadTimeout(t *testing.T) {
	for _, useTLS := range []bool{false, true} {
		name := "h2c"
		if useTLS {
			name = "TLS"
		}
		t.Run(name, func(t *testing.T) { idleConnectionOutlivesReadTimeout(t, useTLS) })
	}
}

func idleConnectionOutlivesReadTimeout(t *testing.T, useTLS bool) {
	log := logger.NewLogger(nil, false)
	s, err := store.NewStore(log, []string{"source"})
	require.NoError(t, err)
	svc := NewConnectService(log, nil, s, nil)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	svc.listen = func(string, string) (net.Listener, error) { return lis, nil }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := iservice.Configuration{}
	var conn net.Conn
	if useTLS {
		cfg.CertPath, cfg.KeyPath = "../flag-sync/test-cert/server-cert.pem", "../flag-sync/test-cert/server-key.pem"
	}
	go func() { _ = svc.serveEndpoint(ctx, cfg) }()

	if useTLS {
		conn, err = tls.Dial("tcp", lis.Addr().String(), &tls.Config{
			InsecureSkipVerify: true, NextProtos: []string{"h2"}, MinVersion: tls.VersionTLS12, //nolint:gosec // test cert
		})
	} else {
		conn, err = net.Dial("tcp", lis.Addr().String())
	}
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, http2.ClientPreface)
	require.NoError(t, err)
	framer := http2.NewFramer(conn, conn)
	require.NoError(t, framer.WriteSettings())

	// longer than the 5 s ReadTimeout
	time.Sleep(7 * time.Second)

	require.NoError(t, framer.WritePing(false, [8]byte{}))
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(3*time.Second)))
	for {
		frame, err := framer.ReadFrame()
		require.NoError(t, err, "the server closed the idle connection")
		switch f := frame.(type) {
		case *http2.GoAwayFrame:
			t.Fatalf("server sent GOAWAY (%v) to an idle connection", f.ErrCode)
		case *http2.PingFrame:
			if f.IsAck() {
				return
			}
		}
	}
}
