package distributions

import (
	"context"
	byteorder "encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// This file runs the built flagd-minimal and flagd-full over Unix sockets: serving flag evaluation and flag
// sync on a socket, and consuming a gRPC sync source on a socket. Released flagd v0.19.0 behaves the same in every
// respect checked here (the probe on #438; the differential in test/upgrade has no socket scenario).

const socketFlags = `{"flags":{"bool-flag":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"on"}}}`

// socketDir is a short directory for socket files: a socket path is limited to about 100 bytes, and t.TempDir is long.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "usk")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// unixClient is an HTTP client that dials the socket whatever the URL says. It speaks HTTP/2 without TLS when h2c is
// set, which is what gRPC needs.
func unixClient(socket string, h2c bool) *http.Client {
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(h2c)
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		Protocols: &protocols,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}}
}

// grpcResolveBoolean calls flagd.evaluation.v2.Service/ResolveBoolean as a gRPC client does (HTTP/2, length-prefixed
// protobuf, status in the trailers) and returns the value, the reason and the grpc-status.
func grpcResolveBoolean(t *testing.T, client *http.Client, key string) (value bool, reason, status string) {
	t.Helper()
	message := append([]byte{0x0a, byte(len(key))}, key...) // field 1: flag_key
	frame := append([]byte{0, 0, 0, 0, 0}, message...)
	byteorder.BigEndian.PutUint32(frame[1:5], uint32(len(message)))
	req, err := http.NewRequest(http.MethodPost, "http://unix/flagd.evaluation.v2.Service/ResolveBoolean", strings.NewReader(string(frame)))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	resp, err := client.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	status = resp.Trailer.Get("Grpc-Status")
	if status == "" {
		status = resp.Header.Get("Grpc-Status") // a trailers-only response
	}
	if len(body) < 5 {
		return false, "", status
	}
	data := body[5:]
	for len(data) > 0 {
		tag := data[0]
		data = data[1:]
		switch {
		case tag == 0x08: // field 1, varint: value
			value = data[0] != 0
			data = data[1:]
		case tag&7 == 2: // a length-delimited field: 2 is the reason, the others are skipped
			n := int(data[0])
			if tag == 0x12 {
				reason = string(data[1 : 1+n])
			}
			data = data[1+n:]
		default:
			t.Fatalf("unexpected field %#x in the response", tag)
		}
	}
	return value, reason, status
}

// ofrepValue evaluates bool-flag through the OFREP endpoint of the port and returns the body.
func ofrepValue(port int) string {
	resp, err := probe.Post(fmt.Sprintf("http://127.0.0.1:%d/ofrep/v1/evaluate/flags/bool-flag", port), "application/json", strings.NewReader(`{"context":{}}`)) //nolint:noctx // a local probe
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}

// listening reports whether something accepts on the TCP port.
func listening(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// socketRun is a distribution started with socket options.
type socketRun struct {
	*process
	args  []string
	ports map[string]int
	bin   string
}

// startOnSockets starts the distribution with a file source and the extra arguments. It does not wait for readiness.
func startOnSockets(t *testing.T, name string, source string, extra ...string) *socketRun {
	t.Helper()
	manifest := filepath.Join(root(t), "distributions", name, "manifest.yaml")
	b := build(t, manifest)
	require.NoError(t, b.err, b.out)
	ports := map[string]int{}
	for _, f := range []string{"port", "management-port", "sync-port", "ofrep-port"} {
		ports[f] = freePort(t)
	}
	args := append([]string{"start"}, portArgs(ports)...)
	if source != "" {
		args = append(args, "--uri", "file:"+source)
	}
	args = append(args, extra...)
	r := &socketRun{args: args, ports: ports, bin: binary(t, manifest)}
	r.process = launch(t, r.bin, args...)
	return r
}

// restart starts the binary again with the same arguments, after the first process has gone.
func (r *socketRun) restart(t *testing.T) {
	t.Helper()
	r.process = launch(t, r.bin, r.args...)
}

func (r *socketRun) exitCode() int { return r.cmd.ProcessState.ExitCode() }

// socketDistributions are the distributions that serve flag evaluation and flag sync.
var socketDistributions = []string{"flagd-minimal", "flagd-full"}

// umask is the umask of the test process, which the binaries it starts inherit.
var umask = func() os.FileMode {
	m := syscall.Umask(0)
	syscall.Umask(m)
	return os.FileMode(m)
}()

// TestServeEvaluationAndSyncOnUnixSockets: with --socket-path and --sync-socket-path the flag evaluation and flag
// sync endpoints listen on the sockets and not on their TCP ports, a gRPC client evaluates over the first, an
// in-process client streams flags over the second and receives a change, and the files go at shutdown.
func TestServeEvaluationAndSyncOnUnixSockets(t *testing.T) {
	for _, name := range socketDistributions {
		t.Run(name, func(t *testing.T) {
			dir := socketDir(t)
			source := filepath.Join(dir, "flags.json")
			writeFile(t, source, socketFlags)
			eval, sync := filepath.Join(dir, "e.sock"), filepath.Join(dir, "s.sock")
			r := startOnSockets(t, name, source, "--socket-path", eval, "--sync-socket-path", sync)
			waitReady(t, r.process, r.ports["management-port"])

			for _, s := range []string{eval, sync} {
				info, err := os.Stat(s)
				require.NoError(t, err)
				require.Equal(t, os.ModeSocket, info.Mode().Type(), s)
				require.Equal(t, os.FileMode(0o777)&^umask, info.Mode().Perm(), "%s is created with the umask and no chmod", s)
			}
			require.False(t, listening(r.ports["port"]), "the evaluation TCP port stays closed")
			require.False(t, listening(r.ports["sync-port"]), "the sync TCP port stays closed")
			require.True(t, listening(r.ports["management-port"]), "the management port is unaffected")
			require.True(t, listening(r.ports["ofrep-port"]), "the OFREP port is unaffected")

			value, reason, status := grpcResolveBoolean(t, unixClient(eval, true), "bool-flag")
			require.Equal(t, "0", status, "gRPC over the evaluation socket")
			require.True(t, value)
			require.Equal(t, "STATIC", reason)

			stream := openSyncStreamOn(t, unixClient(sync, false), "http://unix", `{}`, nil)
			first, ok := stream.next(10 * time.Second)
			require.True(t, ok, "the first flag configuration over the sync socket")
			require.Contains(t, first, "bool-flag")

			writeFile(t, source, `{"flags":{"bool-flag":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"on"},"new-flag":{"state":"ENABLED","variants":{"a":1},"defaultVariant":"a"}}}`)
			for {
				changed, ok := stream.next(30 * time.Second)
				require.True(t, ok, "the change reaches the sync stream")
				if strings.Contains(changed, "new-flag") {
					break
				}
			}

			r.stop(20 * time.Second)
			require.Zero(t, r.exitCode(), r.out.String())
			for _, s := range []string{eval, sync} {
				_, err := os.Stat(s)
				require.ErrorIs(t, err, os.ErrNotExist, "%s is removed at shutdown", s)
			}
		})
	}
}

// TestSocketFileLeftBehindStopsStartup: a socket file that a killed process left behind makes the next start fail
// with "address already in use" and exit 1, as released flagd does; removing the file lets it start.
func TestSocketFileLeftBehindStopsStartup(t *testing.T) {
	for _, name := range socketDistributions {
		t.Run(name, func(t *testing.T) {
			dir := socketDir(t)
			source := filepath.Join(dir, "flags.json")
			writeFile(t, source, socketFlags)
			eval, sync := filepath.Join(dir, "e.sock"), filepath.Join(dir, "s.sock")
			r := startOnSockets(t, name, source, "--socket-path", eval, "--sync-socket-path", sync)
			waitReady(t, r.process, r.ports["management-port"])
			require.NoError(t, r.cmd.Process.Signal(syscall.SIGKILL))
			<-r.done
			for _, s := range []string{eval, sync} {
				info, err := os.Stat(s)
				require.NoError(t, err, "a killed process leaves %s", s)
				require.Equal(t, os.ModeSocket, info.Mode().Type())
			}

			r.restart(t)
			select {
			case <-r.done:
			case <-time.After(30 * time.Second):
				t.Fatalf("the start with a leftover socket file does not stop: %s", r.out.String())
			}
			require.Equal(t, 1, r.exitCode())
			require.Regexp(t, `listen unix (`+regexp.QuoteMeta(eval)+`|`+regexp.QuoteMeta(sync)+`): bind: address already in use`, r.out.String(), "the socket is the cause")

			require.NoError(t, os.Remove(eval))
			require.NoError(t, os.Remove(sync))
			r.restart(t)
			waitReady(t, r.process, r.ports["management-port"])
			value, _, status := grpcResolveBoolean(t, unixClient(eval, true), "bool-flag")
			require.Equal(t, "0", status)
			require.True(t, value)
		})
	}
}

// TestUnusableSocketPathStopsStartup: a directory that does not exist or cannot be written stops startup with exit 1
// and the cause, as released flagd does.
func TestUnusableSocketPathStopsStartup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can write to a read-only directory")
	}
	for _, name := range socketDistributions {
		for _, option := range []string{"--socket-path", "--sync-socket-path"} {
			t.Run(name+option, func(t *testing.T) {
				dir := socketDir(t)
				source := filepath.Join(dir, "flags.json")
				writeFile(t, source, socketFlags)
				readOnly := filepath.Join(dir, "ro")
				require.NoError(t, os.Mkdir(readOnly, 0o500))
				for path, cause := range map[string]string{
					filepath.Join(dir, "missing", "x.sock"): "no such file or directory",
					filepath.Join(readOnly, "x.sock"):       "permission denied",
				} {
					r := startOnSockets(t, name, source, option, path)
					select {
					case <-r.done:
					case <-time.After(30 * time.Second):
						t.Fatalf("startup with %s %s does not stop: %s", option, path, r.out.String())
					}
					require.Equal(t, 1, r.exitCode())
					require.Contains(t, r.out.String(), cause)
				}
			})
		}
	}
}

// TestRelayConsumesSyncSourceOnUnixSocket: a relay serves flag sync on a socket, a second relay uses it as its gRPC
// sync source (grpc://unix://<path>, the form released flagd accepts), a change arrives, and the second relay takes
// the flags again when the first one restarts on the same socket.
func TestRelayConsumesSyncSourceOnUnixSocket(t *testing.T) {
	for _, pair := range [][2]string{{"flagd-minimal", "flagd-full"}, {"flagd-full", "flagd-minimal"}} {
		upstream, downstream := pair[0], pair[1]
		t.Run(upstream+"->"+downstream, func(t *testing.T) {
			dir := socketDir(t)
			source := filepath.Join(dir, "flags.json")
			writeFile(t, source, socketFlags)
			sync := filepath.Join(dir, "s.sock")
			a := startOnSockets(t, upstream, source, "--sync-socket-path", sync)
			waitReady(t, a.process, a.ports["management-port"])

			b := startOnSockets(t, downstream, "", "--uri", "grpc://unix://"+sync)
			waitReady(t, b.process, b.ports["management-port"])
			require.Eventually(t, func() bool { return strings.Contains(ofrepValue(b.ports["ofrep-port"]), `"value":true`) },
				10*time.Second, 100*time.Millisecond, "the flag arrives over the socket: %s", b.out.String())

			flipped := strings.Replace(socketFlags, `"defaultVariant":"on"`, `"defaultVariant":"off"`, 1)
			writeFile(t, source, flipped)
			require.Eventually(t, func() bool { return strings.Contains(ofrepValue(b.ports["ofrep-port"]), `"value":false`) },
				30*time.Second, 100*time.Millisecond, "the change arrives over the socket: %s", b.out.String())

			a.stop(20 * time.Second)
			require.Zero(t, a.exitCode(), a.out.String())
			_, err := os.Stat(sync)
			require.ErrorIs(t, err, os.ErrNotExist)
			require.Contains(t, ofrepValue(b.ports["ofrep-port"]), `"value":false`, "the second relay keeps its flags while the first is down")

			writeFile(t, source, socketFlags)
			a.restart(t)
			waitReady(t, a.process, a.ports["management-port"])
			require.Eventually(t, func() bool { return strings.Contains(ofrepValue(b.ports["ofrep-port"]), `"value":true`) },
				60*time.Second, 200*time.Millisecond, "the second relay reconnects to the restarted first one: %s", b.out.String())
		})
	}
}
